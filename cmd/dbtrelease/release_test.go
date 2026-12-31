package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
)

type testJournal struct {
	cm     *corev1.ConfigMap
	writes int
	fail   int
}

func (j *testJournal) Get(context.Context, string, metav1.GetOptions) (*corev1.ConfigMap, error) {
	return j.cm.DeepCopy(), nil
}
func (j *testJournal) Update(_ context.Context, cm *corev1.ConfigMap, _ metav1.UpdateOptions) (*corev1.ConfigMap, error) {
	j.writes++
	if j.fail == j.writes || j.cm.ResourceVersion != cm.ResourceVersion {
		return nil, errors.New("private-canary")
	}
	j.cm = cm.DeepCopy()
	j.cm.ResourceVersion = strconv.Itoa(j.writes + 1)
	return j.cm.DeepCopy(), nil
}

type testSession struct {
	checked []string
	submits []bool
	after   func(int)
	fail    int
	lost    bool
}

func (s *testSession) Preflight(_ context.Context, rev string) error {
	s.checked = append(s.checked, rev)
	if s.after != nil {
		s.after(len(s.checked))
	}
	if s.fail == len(s.checked) {
		return errors.New("private-canary")
	}
	return nil
}
func (s *testSession) Submit(_ context.Context, create bool) error {
	s.submits = append(s.submits, create)
	if s.lost {
		return errors.New("private-canary")
	}
	return nil
}

func encode(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

type fixture struct {
	p     plan
	a     approval
	j     *testJournal
	s     *testSession
	clock int64
}

func newFixture() *fixture {
	disabled := false
	r := request{DBTRelease: sf.DBTRelease{Connection: "ORG-TEST", Account: "TEST123", Region: "AWS_EU_CENTRAL_1", User: "CI", Role: "ORDERS_DEPLOY", Warehouse: "BUILD", Database: "DB", Schema: "S", Project: "P", Repository: "REPO", Origin: "https://example.org/orders.git", Commit: strings.Repeat("a", 40), ProjectDirectory: "orders", Runtime: "1.12.3", Target: "test"}, Profile: "orders", AutoCompile: &disabled, DefaultWriteback: &disabled, ExternalAccessIntegrations: []string{}}
	p := plan{ExecutionFrozen: true, WritersFrozen: true, ProfileVerified: true, Request: r}
	a := approval{ReviewID: "review-1", Namespace: "delivery", JournalUID: "trusted-uid", QualificationID: "rehearsal-1", Sequence: 1, Action: "create", ApprovedAt: 100, ExpiresAt: 200, Request: r}
	q := qualification{ID: a.QualificationID, Account: r.Account, Region: r.Region, Runtime: r.Runtime, ExpiresAt: 210, MutableLive: true, CommitPaths: true, NoAutomaticActions: true}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: r.journalName(), Namespace: a.Namespace, UID: "trusted-uid", ResourceVersion: "1"}, Data: map[string]string{qualificationKey: encode(q)}}
	return &fixture{p, a, &testJournal{cm: cm}, &testSession{}, 120}
}
func (f *fixture) run(t *testing.T) (string, error) {
	t.Helper()
	return run(t.Context(), f.p, f.a, f.j, func() time.Time { return time.Unix(f.clock, 0) }, func(context.Context) (session, func(), error) { return f.s, func() {}, nil })
}
func (f *fixture) next(action, commit string) {
	f.a.PreviousCommit = f.a.Request.Commit
	f.a.Action = action
	f.a.HistoryReviewID = ""
	if action == "confirm" || action == "restore" {
		f.a.HistoryReviewID = "history-1"
	}
	f.a.Sequence++
	f.a.ReviewID = "review-" + strconv.FormatInt(f.a.Sequence, 10)
	f.a.Request.Commit = commit
	f.p.Request.Commit = commit
}

func TestApprovedRelease(t *testing.T) {
	f := newFixture()
	original := f.p.Request.Commit
	state, err := f.run(t)
	require.NoError(t, err)
	require.Equal(t, "Verified", state)
	require.Equal(t, []string{"", "", original}, f.s.checked)
	_, err = f.run(t)
	require.NoError(t, err)
	require.Len(t, f.s.submits, 1)
	f.next("deploy", strings.Repeat("b", 40))
	_, err = f.run(t)
	require.NoError(t, err)
	require.Equal(t, []string{original, original, f.p.Request.Commit}, f.s.checked[len(f.s.checked)-3:])
	f.next("deploy", original)
	_, err = f.run(t)
	require.NoError(t, err)
	require.Equal(t, []bool{true, false, false}, f.s.submits)
	require.NotContains(t, f.j.cm.Data[journalKey], "orders")
}

func TestDBTReleaseApproval(t *testing.T) {
	for label, edit := range map[string]func(*fixture){
		"account":        func(f *fixture) { f.p.Request.Account = "PROD123" },
		"profile":        func(f *fixture) { f.p.Request.Profile = "private-canary" },
		"target":         func(f *fixture) { f.p.Request.Target = "prod" },
		"directory":      func(f *fixture) { f.p.Request.ProjectDirectory = "other" },
		"revision":       func(f *fixture) { f.p.Request.Commit = strings.Repeat("b", 40) },
		"unknown safety": func(f *fixture) { f.p.Request.AutoCompile = nil; f.a.Request = f.p.Request },
		"compile":        func(f *fixture) { *f.p.Request.AutoCompile = true },
		"integrations": func(f *fixture) {
			f.p.Request.ExternalAccessIntegrations = []string{"EGRESS"}
			f.a.Request = f.p.Request
		},
		"missing integrations":  func(f *fixture) { f.p.Request.ExternalAccessIntegrations = nil; f.a.Request = f.p.Request },
		"unreviewed":            func(f *fixture) { f.p.ProfileVerified = false },
		"active writer":         func(f *fixture) { f.p.WritersFrozen = false },
		"active run":            func(f *fixture) { f.p.ExecutionFrozen = false },
		"stale":                 func(f *fixture) { f.clock = f.a.ExpiresAt },
		"future":                func(f *fixture) { f.clock = 50 },
		"old uid":               func(f *fixture) { f.j.cm.UID = "replaced" },
		"missing qualification": func(f *fixture) { delete(f.j.cm.Data, qualificationKey) },
		"wrong rehearsal":       func(f *fixture) { f.a.QualificationID = "other" },
		"unsupported": func(f *fixture) {
			f.j.cm.Data[qualificationKey] = strings.ReplaceAll(f.j.cm.Data[qualificationKey], "true", "false")
		},
		"damaged receipt": func(f *fixture) { f.j.cm.Data[journalKey] = "{}" },
		"empty receipt":   func(f *fixture) { f.j.cm.Data[journalKey] = "" },
		"create only":     func(f *fixture) { f.a.Action = "deploy" },
	} {
		t.Run(label, func(t *testing.T) {
			f := newFixture()
			edit(f)
			_, err := f.run(t)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-canary")
			require.Empty(t, f.s.checked)
			require.Empty(t, f.s.submits)
			require.Zero(t, f.j.writes)
		})
	}
	prod := newFixture()
	prod.p.Request.Account = "PROD123"
	prod.p.Request.Connection = "ORG-PROD"
	prod.p.Request.Target = "prod"
	prod.a.Request = prod.p.Request
	prod.j.cm.Name = prod.p.Request.journalName()
	prod.j.cm.Data[qualificationKey] = strings.ReplaceAll(prod.j.cm.Data[qualificationKey], "TEST123", "PROD123")
	require.NotEqual(t, newFixture().j.cm.Name, prod.j.cm.Name)
	_, err := prod.run(t)
	require.NoError(t, err)
}

func TestDBTReleaseRestart(t *testing.T) {
	f := newFixture()
	f.s.lost = true
	_, err := f.run(t)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-canary")
	require.Len(t, f.s.submits, 1)
	require.Contains(t, f.j.cm.Data[journalKey], "Pending")
	f.s = &testSession{}
	_, err = f.run(t)
	require.Error(t, err)
	attempted := f.a.Request.Commit
	f.next("deploy", strings.Repeat("b", 40))
	_, err = f.run(t)
	require.Error(t, err)
	require.Empty(t, f.s.checked)
	f.a.Action = "confirm"
	f.a.Request.Commit = attempted
	f.p.Request = f.a.Request
	_, err = f.run(t)
	require.ErrorIs(t, err, errApproval)
	f.a.HistoryReviewID = "history-1"
	_, err = f.run(t)
	require.NoError(t, err)
	require.Empty(t, f.s.submits)
	require.Equal(t, []string{attempted}, f.s.checked)
	require.Contains(t, f.j.cm.Data[journalKey], "Verified")
}

func TestDBTReleaseRestore(t *testing.T) {
	f := newFixture()
	_, err := f.run(t)
	require.NoError(t, err)
	initial := f.p.Request.Commit
	f.next("deploy", strings.Repeat("b", 40))
	f.s.lost = true
	_, err = f.run(t)
	require.Error(t, err)
	f.next("restore", initial)
	f.s = &testSession{fail: 1}
	_, err = f.run(t)
	require.Error(t, err)
	require.Contains(t, f.j.cm.Data[journalKey], "Pending")
	_, err = f.run(t)
	require.NoError(t, err)
	require.Empty(t, f.s.submits)
	f.next("deploy", strings.Repeat("c", 40))
	f.a.Request.Profile = "different"
	f.p.Request = f.a.Request
	_, err = f.run(t)
	require.Error(t, err)
	require.Empty(t, f.s.submits)
}

func TestDBTReleaseRaces(t *testing.T) {
	for _, test := range []string{"intent conflict", "revocation", "drift", "expiry", "verification", "receipt conflict"} {
		t.Run(test, func(t *testing.T) {
			f := newFixture()
			switch test {
			case "intent conflict":
				f.j.fail = 1
			case "revocation":
				f.s.after = func(i int) {
					if i == 2 {
						f.j.cm.ResourceVersion = "changed"
					}
				}
			case "drift":
				f.s.fail = 2
			case "expiry":
				f.s.after = func(i int) {
					if i == 2 {
						f.clock = f.a.ExpiresAt
					}
				}
			case "verification":
				f.s.fail = 3
			case "receipt conflict":
				f.j.fail = 2
			}
			_, err := f.run(t)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-canary")
			if test == "receipt conflict" || test == "verification" {
				require.Len(t, f.s.submits, 1)
			} else {
				require.Empty(t, f.s.submits)
			}
			if test != "intent conflict" {
				require.Contains(t, f.j.cm.Data[journalKey], "Pending")
				f.s = &testSession{}
				_, err = f.run(t)
				require.Error(t, err)
				require.Empty(t, f.s.submits)
			}
		})
	}
}
