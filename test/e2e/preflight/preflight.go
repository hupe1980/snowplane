// Package preflight validates sandbox settings without loading credentials.
package preflight

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	identityRE = regexp.MustCompile(`^SNOWPLANE_E2E_[A-Z0-9_]{1,60}$`)
	accountRE  = regexp.MustCompile(`^[A-Za-z0-9_]+-[A-Za-z0-9_]+$`)
	labelRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
)

// Run owns the only append handle to a fresh per-exercise record.
type Run struct {
	Account, User, Role, Prefix string
	owner                       string
	mu                          sync.Mutex
	log                         *os.File
}

// Open checks opt-in and dedicated identity constraints before reading any
// authentication material. An existing ledger is never replaced or appended to.
func Open(get func(string) string) (*Run, error) {
	if get("SNOWPLANE_E2E_OPT_IN") != "isolated-sandbox" {
		return nil, errors.New("live testing requires explicit isolated-sandbox opt-in")
	}
	if event := get("GITHUB_EVENT_NAME"); event != "" && (event != "workflow_dispatch" || get("GITHUB_REF_PROTECTED") != "true" || get("GITHUB_REF_TYPE") != "tag") {
		return nil, errors.New("live CI must use a manual dispatch from a protected tag")
	}
	r := &Run{Account: get("SNOWFLAKE_ACCOUNT"), User: get("SNOWFLAKE_USER"), Role: get("SNOWFLAKE_ROLE"), owner: get("SNOWPLANE_E2E_OWNER")}
	if !accountRE.MatchString(r.Account) || !strings.EqualFold(r.Account, get("SNOWPLANE_E2E_ACCOUNT")) {
		return nil, errors.New("the dedicated org-account scope must match the configured sandbox")
	}
	if !identityRE.MatchString(r.User) || !identityRE.MatchString(r.Role) || strings.Contains(r.Role, "ADMIN") {
		return nil, errors.New("a dedicated SNOWPLANE_E2E_ user and non-administrative role are required")
	}
	path := get("SNOWPLANE_E2E_LEDGER")
	if !labelRE.MatchString(r.owner) || !filepath.IsAbs(path) {
		return nil, errors.New("set a cleanup owner and absolute path for a new ledger")
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	r.Prefix = "E2E_" + strings.ToUpper(hex.EncodeToString(nonce[:])) + "_"
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, errors.New("cannot create an exclusive sandbox ledger")
	}
	r.log = f
	if err := r.Record("start", "run", r.Prefix); err != nil {
		_ = f.Close()
		return nil, err
	}
	return r, nil
}

// CheckSession verifies metadata returned by the active Snowflake session
// before any mutation, including cluster provisioning.
func (r *Run) CheckSession(account, user, role string) error {
	if !strings.EqualFold(r.Account, account) || user != r.User || role != r.Role {
		return errors.New("active session does not match the approved sandbox")
	}
	return nil
}

// Record persists a scoped identifier before dispatch. It never accepts raw
// SQL, provider responses, usernames, credential data or arbitrary annotations.
func (r *Run) Record(operation, kind, name string) error {
	canonical := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	if !strings.HasPrefix(canonical, r.Prefix) || !labelRE.MatchString(name) || !labelRE.MatchString(kind) || !labelRE.MatchString(operation) {
		return errors.New("refusing an effect outside the run scope")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := struct {
		Time      time.Time `json:"time"`
		Run       string    `json:"run"`
		Owner     string    `json:"owner"`
		Operation string    `json:"operation"`
		Kind      string    `json:"kind"`
		Name      string    `json:"name"`
	}{time.Now().UTC(), r.Prefix, r.owner, operation, kind, name}
	if err := json.NewEncoder(r.log).Encode(entry); err != nil {
		return errors.New("could not write live exercise ledger")
	}
	if err := r.log.Sync(); err != nil {
		return errors.New("could not sync live exercise ledger")
	}
	return nil
}

// Close releases the ledger after all cleanup outcomes have been recorded.
func (r *Run) Close() error { return r.log.Close() }
