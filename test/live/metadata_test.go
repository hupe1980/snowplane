//go:build live

package live

import (
	"cmp"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
)

// TestLiveMetadata uses the operator's connection and observation paths.
// Keep credentials, account identifiers and driver messages out of test logs.
func TestLiveMetadata(t *testing.T) {
	cfg := sf.Config{
		Account:      os.Getenv("SNOWFLAKE_ACCOUNT"),
		User:         os.Getenv("SNOWFLAKE_USER"),
		Role:         os.Getenv("SNOWFLAKE_ROLE"),
		Password:     []byte(cmp.Or(os.Getenv("SNOWFLAKE_PASSWORD"), os.Getenv("SNOWFLAKE_PAT"))),
		PrivateKey:   []byte(os.Getenv("SNOWFLAKE_PRIVATE_KEY")),
		MaxOpenConns: 1,
	}
	if os.Getenv("SNOWFLAKE_INTEGRATION") != "true" || cfg.Account == "" || cfg.User == "" || cfg.Role == "" {
		t.Fatal("set SNOWFLAKE_INTEGRATION=true and supply the test account, user and role")
	}
	if (len(cfg.Password) == 0) == (len(cfg.PrivateKey) == 0) {
		t.Fatal("supply a password or token, or a PEM private key")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	client, err := sf.NewClient(cfg)
	if err != nil {
		t.Fatal("cannot configure Snowflake client")
	}
	defer client.Close()
	id, err := client.SessionIdentity(ctx)
	if err != nil {
		t.Fatal("Snowflake session verification failed")
	}
	var org, account string
	err = client.QueryRow(ctx, "SELECT CURRENT_ORGANIZATION_NAME(), CURRENT_ACCOUNT_NAME()").Scan(&org, &account)
	if err != nil || !strings.EqualFold(org+"-"+account, cfg.Account) ||
		!strings.EqualFold(id.User, cfg.User) || !strings.EqualFold(id.Role, cfg.Role) {
		t.Fatal("active account, user or role does not match the test configuration")
	}
	t.Run("role", func(t *testing.T) {
		o, err := sf.NewAccountRoleClient(client).Observe(ctx, sf.NewAccountObjectIdentifier(id.Role))
		if err != nil || !o.Exists || o.ShowOutput.Name != id.Role {
			t.Fatal("cannot observe the active role")
		}
	})
	if name := os.Getenv("SNOWFLAKE_DATABASE"); name != "" {
		t.Run("database", func(t *testing.T) {
			o, err := sf.NewDatabaseClient(client).Observe(ctx, sf.NewAccountObjectIdentifier(name))
			if err != nil || !o.Exists || o.ShowOutput.Name != name || o.Parameters == nil {
				t.Fatal("cannot observe the requested database and parameters")
			}
		})
	}
	if name := os.Getenv("SNOWFLAKE_WAREHOUSE"); name != "" {
		t.Run("warehouse", func(t *testing.T) {
			o, err := sf.NewWarehouseClient(client).Observe(ctx, sf.NewAccountObjectIdentifier(name))
			if err != nil || !o.Exists || o.ShowOutput.Name != name || o.Parameters == nil {
				t.Fatal("cannot observe the requested warehouse and parameters")
			}
		})
	}
}
