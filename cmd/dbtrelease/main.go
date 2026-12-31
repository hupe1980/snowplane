// Command dbtrelease checks a resolved release plan offline. Dispatch is
// restricted to an explicitly authorized one-shot job inside Kubernetes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/snowflakedb/gosnowflake/v2"
	core "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"

	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
)

const usage = "dbtrelease -plan FILE [-approval FILE [-apply -key-file FILE]]"

func main() {
	// The driver can include sensitive context in diagnostic messages.
	gosnowflake.GetLogger().SetOutput(io.Discard)
	result, err := command(os.Args[1:], time.Now)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(result)
}

func readFile(path string) []byte {
	file, err := os.Open(path) //nolint:gosec // Paths come from the trusted job's flags, never plan fields.
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxInput+1))
	if err != nil || len(data) > maxInput {
		clear(data)
		return nil
	}
	return data
}

func command(args []string, now func() time.Time) (string, error) {
	flags := flag.NewFlagSet("dbtrelease", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	planPath := flags.String("plan", "", "resolved plan JSON")
	approvalPath := flags.String("approval", "", "protected approval JSON")
	keyPath := flags.String("key-file", "", "mounted private key")
	apply := flags.Bool("apply", false, "use the protected in-cluster journal")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return usage + "\nOffline by default. Prints the required journal name, or checks an independent approval.\nOnly use -apply inside a qualified platform job.", nil
	} else if err != nil || flags.NArg() != 0 || *planPath == "" || *apply != (*keyPath != "") || *apply && *approvalPath == "" {
		return "", errors.New(usage)
	}

	var p plan
	if !decode(readFile(*planPath), &p) || !p.valid() {
		return "", errors.New("invalid or unsafe plan: check the request, profile and freeze")
	}
	if *approvalPath == "" {
		return p.Request.journalName(), nil
	}
	var a approval
	if !decode(readFile(*approvalPath), &a) || !a.matches(p, now().Unix()) {
		return "", errApproval
	}
	if !*apply {
		return "ApprovalMatched", nil
	}

	cfg, err := rest.InClusterConfig()
	if err != nil {
		return "", errJournal
	}
	api, err := core.NewForConfig(cfg)
	if err != nil {
		return "", errJournal
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return run(ctx, p, a, api.ConfigMaps(a.Namespace), now, func(ctx context.Context) (session, func(), error) {
		r := p.Request.DBTRelease
		pool, err := sf.NewClient(sf.Config{Account: r.Connection, User: r.User, Role: r.Role, Warehouse: r.Warehouse,
			PrivateKey: readFile(*keyPath), MaxOpenConns: 1, StatementTimeoutSeconds: 90})
		if err != nil {
			return nil, nil, errSession
		}
		conn, discard, err := pool.IsolatedSession(ctx, "")
		if err != nil {
			_ = pool.Close()
			return nil, nil, errSession
		}
		return sf.NewDBTReleaseClient(conn, r), func() { discard(ctx); _ = pool.Close() }, nil
	})
}
