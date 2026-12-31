package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	kjson "sigs.k8s.io/json"

	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
)

const (
	qualificationKey = "qualification.json"
	journalKey       = "journal.json"
	pending          = "Pending"
	verified         = "Verified"
	create           = "create"
	deploy           = "deploy"
	confirm          = "confirm"
	restore          = "restore"
	maxInput         = 64 << 10
)

var (
	safeID      = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)
	revision    = regexp.MustCompile(`^[a-f0-9]{40}$`)
	errApproval = errors.New("release blocked: check independent approval, sequence and expiry")
	errJournal  = errors.New("release blocked: check journal identity, qualification and resource version")
	errPending  = errors.New("release held: freeze jobs and inspect Snowflake history and the journal before recovery")
	errSession  = errors.New("release blocked: cannot verify session, repository or project")
)

type request struct {
	sf.DBTRelease
	Profile                    string   `json:"profile"`
	AutoCompile                *bool    `json:"autoCompile"`
	DefaultWriteback           *bool    `json:"defaultWriteback"`
	ExternalAccessIntegrations []string `json:"externalAccessIntegrations"`
}

type plan struct {
	Request         request `json:"request"`
	ExecutionFrozen bool    `json:"executionFrozen"`
	WritersFrozen   bool    `json:"writersFrozen"`
	ProfileVerified bool    `json:"profileVerified"`
}

type approval struct {
	Request         request `json:"request"`
	ReviewID        string  `json:"reviewID"`
	Namespace       string  `json:"namespace"`
	JournalUID      string  `json:"journalUID"`
	QualificationID string  `json:"qualificationID"`
	HistoryReviewID string  `json:"historyReviewID,omitempty"`
	Sequence        int64   `json:"sequence"`
	Action          string  `json:"action"`
	PreviousCommit  string  `json:"previousCommit"`
	ApprovedAt      int64   `json:"approvedAt"`
	ExpiresAt       int64   `json:"expiresAt"`
}

// A platform-owned rehearsal record is independent of the release request.
type qualification struct {
	ID                 string `json:"id"`
	Account            string `json:"account"`
	Region             string `json:"region"`
	Runtime            string `json:"runtime"`
	ExpiresAt          int64  `json:"expiresAt"`
	MutableLive        bool   `json:"mutableLive"`
	CommitPaths        bool   `json:"commitPaths"`
	NoAutomaticActions bool   `json:"noAutomaticActions"`
}

type receipt struct {
	Phase          string `json:"phase"`
	ReviewID       string `json:"reviewID"`
	Sequence       int64  `json:"sequence"`
	Scope          string `json:"scope"`
	Approval       string `json:"approval"`
	Commit         string `json:"commit"`
	PreviousCommit string `json:"previousCommit"`
}

type journal interface {
	Get(context.Context, string, metav1.GetOptions) (*corev1.ConfigMap, error)
	Update(context.Context, *corev1.ConfigMap, metav1.UpdateOptions) (*corev1.ConfigMap, error)
}
type session interface {
	Preflight(context.Context, string) error
	Submit(context.Context, bool) error
}
type connect func(context.Context) (session, func(), error)

func decode(data []byte, dst any) bool {
	if len(data) > maxInput {
		return false
	}
	issues, err := kjson.UnmarshalStrict(data, dst)
	return err == nil && len(issues) == 0
}

// These digests identify resources and detect plan changes. Authorization
// comes from the independently mounted approval and protected journal.
func digest[T request | approval | [5]string](v T) string {
	data, _ := json.Marshal(v) // All three types contain only JSON primitives.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r request) journalName() string {
	return "snowplane-dbt-" + digest([5]string{r.Account, r.Region, r.Database, r.Schema, r.Project})[:24]
}
func (r request) scope() string {
	r.Commit = ""
	return digest(r)
}
func (p plan) valid() bool {
	r := p.Request
	return p.ExecutionFrozen && p.WritersFrozen && p.ProfileVerified && r.Valid() && safeID.MatchString(r.Profile) &&
		r.AutoCompile != nil && !*r.AutoCompile && r.DefaultWriteback != nil && !*r.DefaultWriteback &&
		r.ExternalAccessIntegrations != nil && len(r.ExternalAccessIntegrations) == 0
}
func (a approval) current(now int64) bool {
	return a.ApprovedAt > 0 && a.ApprovedAt <= now && now < a.ExpiresAt && a.ExpiresAt-a.ApprovedAt <= 3600
}
func (a approval) matches(p plan, now int64) bool {
	if !p.valid() || !reflect.DeepEqual(a.Request, p.Request) || !a.current(now) ||
		!safeID.MatchString(a.ReviewID) || !safeID.MatchString(a.QualificationID) || !safeID.MatchString(a.JournalUID) ||
		len(validation.IsDNS1123Label(a.Namespace)) != 0 {
		return false
	}
	switch a.Action {
	case create:
		return a.Sequence == 1 && a.PreviousCommit == "" && a.HistoryReviewID == ""
	case deploy:
		return a.Sequence > 1 && revision.MatchString(a.PreviousCommit) && a.PreviousCommit != a.Request.Commit && a.HistoryReviewID == ""
	case confirm, restore:
		return a.Sequence > 1 && revision.MatchString(a.PreviousCommit) && safeID.MatchString(a.HistoryReviewID) && (a.Action == confirm) == (a.PreviousCommit == a.Request.Commit)
	default:
		return false
	}
}

func (a approval) qualified(cm *corev1.ConfigMap, now int64) bool {
	r := a.Request
	var q qualification
	return cm != nil && cm.Name == r.journalName() && cm.Namespace == a.Namespace && string(cm.UID) == a.JournalUID &&
		cm.ResourceVersion != "" && cm.DeletionTimestamp == nil && a.current(now) && decode([]byte(cm.Data[qualificationKey]), &q) &&
		q.ID == a.QualificationID && q.Account == r.Account && q.Region == r.Region && q.Runtime == r.Runtime &&
		q.ExpiresAt > now && q.MutableLive && q.CommitPaths && q.NoAutomaticActions
}

// transition never turns Pending into a new submission, even after restart
// with an updated plan. Only read-only confirm or restore can clear the hold.
func (a approval) transition(cm *corev1.ConfigMap) (receipt, error) {
	next := receipt{Phase: pending, ReviewID: a.ReviewID, Sequence: a.Sequence, Scope: a.Request.scope(), Approval: digest(a), Commit: a.Request.Commit, PreviousCommit: a.PreviousCommit}
	raw, exists := cm.Data[journalKey]
	if !exists && a.Action == create {
		return next, nil
	}
	var last receipt
	if !decode([]byte(raw), &last) || last.Scope != next.Scope || !safeID.MatchString(last.ReviewID) ||
		!revision.MatchString(last.Commit) || last.Sequence < 1 || len(last.Approval) != 64 ||
		(last.Sequence == 1 && last.PreviousCommit != "") || (last.Sequence > 1 && !revision.MatchString(last.PreviousCommit)) {
		return receipt{}, errJournal
	}
	if last.Phase == verified && last.Approval == next.Approval {
		next.Phase = verified
		if last == next {
			return last, nil
		}
		return receipt{}, errJournal
	}
	follows := next.Sequence == last.Sequence+1 && next.PreviousCommit == last.Commit && last.ReviewID != next.ReviewID
	switch last.Phase {
	case pending:
		if follows && ((a.Action == confirm && next.Commit == last.Commit) || (a.Action == restore && next.Commit == last.PreviousCommit)) {
			return next, nil
		}
		return receipt{}, errPending
	case verified:
		if follows && a.Action == deploy && next.Commit != last.Commit {
			return next, nil
		}
	}
	return receipt{}, errApproval
}

func save(ctx context.Context, j journal, cm *corev1.ConfigMap, r receipt) (*corev1.ConfigMap, error) {
	updated := cm.DeepCopy()
	data, _ := json.Marshal(r)
	updated.Data[journalKey] = string(data)
	out, err := j.Update(ctx, updated, metav1.UpdateOptions{})
	if err != nil || out == nil || out.UID != cm.UID || out.ResourceVersion == cm.ResourceVersion ||
		out.DeletionTimestamp != nil || !reflect.DeepEqual(out.Data, updated.Data) {
		return nil, errPending
	}
	return out, nil
}

func run(ctx context.Context, p plan, a approval, j journal, now func() time.Time, open connect) (string, error) {
	if !a.matches(p, now().Unix()) {
		return "", errApproval
	}
	cm, err := j.Get(ctx, p.Request.journalName(), metav1.GetOptions{})
	if err != nil || !a.qualified(cm, now().Unix()) {
		return "", errJournal
	}
	next, err := a.transition(cm)
	if err != nil {
		return "", err
	}
	if next.Phase == verified {
		return "AlreadyRecorded", nil
	}

	client, closeSession, err := open(ctx)
	if err != nil {
		return "", errSession
	}
	defer closeSession()
	if a.Action == create || a.Action == deploy {
		if client.Preflight(ctx, a.PreviousCommit) != nil || !a.qualified(cm, now().Unix()) {
			return "", errSession
		}
		cm, err = save(ctx, j, cm, next)
		if err != nil {
			return "", errPending
		}
		// A concurrent edit, even a fresh qualification, invalidates this attempt.
		if client.Preflight(ctx, a.PreviousCommit) != nil {
			return "", errPending
		}
		current, err := j.Get(ctx, cm.Name, metav1.GetOptions{})
		if err != nil || !a.qualified(current, now().Unix()) || current.ResourceVersion != cm.ResourceVersion ||
			!reflect.DeepEqual(current.Data, cm.Data) || ctx.Err() != nil {
			return "", errPending
		}
		if client.Submit(ctx, a.Action == create) != nil {
			return "", errPending
		}
	}
	// Recovery is read-only in Snowflake. The approver must have fenced the
	// previous job and checked for in-flight queries before signing off.
	if client.Preflight(ctx, next.Commit) != nil || !a.qualified(cm, now().Unix()) {
		return "", errPending
	}
	next.Phase = verified
	if _, err = save(ctx, j, cm, next); err != nil {
		return "", errPending
	}
	return verified, nil
}
