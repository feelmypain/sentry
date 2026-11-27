package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAllPermissions(t *testing.T) {
	want := []string{
		PermTasksRun,
		PermChatUse,
		PermFindingsManage,
		PermAssetsManage,
		PermWorkspaceWrite,
		PermTrafficView,
		PermLogsView,
		PermModelsManage,
		PermAgentsManage,
		PermGuardrailsManage,
		PermSettingsManage,
		PermUsersManage,
	}
	got := AllPermissions()
	if len(got) != 12 {
		t.Fatalf("len(AllPermissions())=%d, want 12", len(got))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllPermissions()=%v, want %v", got, want)
	}

	// Mutating the returned slice must not affect subsequent calls.
	got[0] = "tampered:perm"
	got2 := AllPermissions()
	if got2[0] != PermTasksRun {
		t.Fatalf("AllPermissions() did not return a fresh slice: got2[0]=%q", got2[0])
	}
}

func TestDefaultUserPermissions(t *testing.T) {
	want := []string{
		PermTasksRun,
		PermChatUse,
		PermFindingsManage,
		PermAssetsManage,
		PermWorkspaceWrite,
	}
	got := DefaultUserPermissions()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DefaultUserPermissions()=%v, want %v", got, want)
	}
	for _, p := range got {
		if !ValidPermission(p) {
			t.Fatalf("default permission %q is not valid", p)
		}
	}

	// Mutating the returned slice must not affect subsequent calls.
	got[0] = "tampered:perm"
	if DefaultUserPermissions()[0] != PermTasksRun {
		t.Fatalf("DefaultUserPermissions() did not return a fresh slice")
	}
}

func TestValidPermission(t *testing.T) {
	for _, p := range AllPermissions() {
		if !ValidPermission(p) {
			t.Fatalf("ValidPermission(%q)=false, want true", p)
		}
	}
	invalid := []string{
		"",
		" ",
		"tasks:read",
		"TASKS:RUN",
		" tasks:run",
		"tasks:run ",
		"*",
		"admin",
		"users:delete",
	}
	for _, p := range invalid {
		if ValidPermission(p) {
			t.Fatalf("ValidPermission(%q)=true, want false", p)
		}
	}
}

func TestNormalizePermissions(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "nil input returns non-nil empty slice",
			in:   nil,
			want: []string{},
		},
		{
			name: "empty input returns non-nil empty slice",
			in:   []string{},
			want: []string{},
		},
		{
			name: "all invalid filtered out",
			in:   []string{"", "bogus", "TASKS:RUN", "tasks:run "},
			want: []string{},
		},
		{
			name: "deduplicates and restores canonical order",
			in: []string{
				PermUsersManage,
				PermChatUse,
				"unknown:perm",
				PermUsersManage,
				PermTasksRun,
				PermLogsView,
				PermChatUse,
			},
			want: []string{
				PermTasksRun,
				PermChatUse,
				PermLogsView,
				PermUsersManage,
			},
		},
		{
			name: "reversed full list normalizes to AllPermissions",
			in: func() []string {
				all := AllPermissions()
				rev := make([]string, 0, len(all)+2)
				rev = append(rev, "invalid:one")
				for i := len(all) - 1; i >= 0; i-- {
					rev = append(rev, all[i])
				}
				rev = append(rev, PermTasksRun, "invalid:two")
				return rev
			}(),
			want: AllPermissions(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizePermissions(tc.in)
			if got == nil {
				t.Fatal("NormalizePermissions returned nil slice; want non-nil for JSON []")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("NormalizePermissions(%v)=%v, want %v", tc.in, got, tc.want)
			}
			if len(got) == 0 {
				b, err := json.Marshal(got)
				if err != nil {
					t.Fatal(err)
				}
				if string(b) != "[]" {
					t.Fatalf("marshaled empty permissions=%s, want []", string(b))
				}
			}
		})
	}
}

func TestNormalizeAdminAuditFilter(t *testing.T) {
	tests := []struct {
		name string
		in   AdminAuditFilter
		want AdminAuditFilter
	}{
		{
			name: "zero values get defaults",
			in:   AdminAuditFilter{},
			want: AdminAuditFilter{Limit: 50, Offset: 0},
		},
		{
			name: "negative limit and offset clamped",
			in:   AdminAuditFilter{Limit: -10, Offset: -5},
			want: AdminAuditFilter{Limit: 50, Offset: 0},
		},
		{
			name: "limit above max clamped to 200",
			in:   AdminAuditFilter{Limit: 500, Offset: 25},
			want: AdminAuditFilter{Limit: 200, Offset: 25},
		},
		{
			name: "valid bounds preserved and whitespace trimmed",
			in: AdminAuditFilter{
				Actor:  " Sentry ",
				Target: "\talice\n",
				Action: " user.update ",
				Query:  "  revoke ",
				Limit:  200,
				Offset: 10,
			},
			want: AdminAuditFilter{
				Actor:  "Sentry",
				Target: "alice",
				Action: "user.update",
				Query:  "revoke",
				Limit:  200,
				Offset: 10,
			},
		},
		{
			name: "minimum positive limit preserved",
			in:   AdminAuditFilter{Limit: 1, Offset: 0},
			want: AdminAuditFilter{Limit: 1, Offset: 0},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeAdminAuditFilter(tc.in)
			if got != tc.want {
				t.Fatalf("normalizeAdminAuditFilter(%+v)=%+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestUsersAndDBOptimizationsPG(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	suffix := fmt.Sprintf("u%d", time.Now().UnixNano())
	userA := "test_" + suffix + "_a"
	userB := "test_" + suffix + "_b"
	ownerU := "test_" + suffix + "_own"
	t.Cleanup(func() {
		_, _ = d.DeleteUser(userA)
		_, _ = d.DeleteUser(userB)
		_, _ = d.DeleteUser(ownerU)
	})

	created, err := d.CreateUserIfAbsent(userA, "hash-a", "")
	if err != nil || !created {
		t.Fatalf("CreateUserIfAbsent: created=%v err=%v", created, err)
	}
	createdDup, err := d.CreateUserIfAbsent(userA, "hash-dup", "user")
	if err != nil || createdDup {
		t.Fatalf("duplicate CreateUserIfAbsent: created=%v err=%v", createdDup, err)
	}

	uA, hashA, ok, err := d.GetUserAuthFull(userA)
	if err != nil || !ok || uA == nil || hashA != "hash-a" {
		t.Fatalf("GetUserAuthFull: u=%+v hash=%q ok=%v err=%v", uA, hashA, ok, err)
	}
	if !uA.Enabled || uA.Role != "user" || uA.TokenVersion != 1 || !reflect.DeepEqual(uA.Permissions, DefaultUserPermissions()) {
		t.Fatalf("unexpected default user fields: %+v", uA)
	}

	if err := d.TouchUserLogin(userA); err != nil {
		t.Fatal(err)
	}
	uA, err = d.GetUser(userA)
	if err != nil || uA == nil || uA.LastLoginAt == nil || uA.TokenVersion != 1 {
		t.Fatalf("TouchUserLogin did not populate last_login_at or preserve token_version: u=%+v err=%v", uA, err)
	}

	disabled := false
	maxTasks := 4
	notes := "analyst"
	newPerms := []string{PermLogsView, "invalid:perm", PermTasksRun, PermLogsView}
	updated, err := d.UpdateUser(userA, UserUpdatePatch{
		Enabled:            &disabled,
		MaxConcurrentTasks: &maxTasks,
		Notes:              &notes,
		Permissions:        &newPerms,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Enabled || updated.MaxConcurrentTasks != 4 || updated.Notes != "analyst" || updated.TokenVersion != 1 ||
		!reflect.DeepEqual(updated.Permissions, []string{PermTasksRun, PermLogsView}) {
		t.Fatalf("UpdateUser mismatch: %+v", updated)
	}

	// Password update via UpdateUser bumps token_version (1 -> 2).
	newHash1 := "hash-a-v2"
	updatedPW, err := d.UpdateUser(userA, UserUpdatePatch{PasswordHash: &newHash1})
	if err != nil {
		t.Fatal(err)
	}
	if updatedPW.TokenVersion != 2 {
		t.Fatalf("UpdateUser(PasswordHash) token_version=%d, want 2", updatedPW.TokenVersion)
	}
	uA, hashA, ok, err = d.GetUserAuthFull(userA)
	if err != nil || !ok || hashA != newHash1 || uA.TokenVersion != 2 {
		t.Fatalf("GetUserAuthFull after UpdateUser(PasswordHash): u=%+v hash=%q ok=%v err=%v", uA, hashA, ok, err)
	}

	// SetUserPassword bumps token_version (2 -> 3).
	newHash2 := "hash-a-v3"
	if err := d.SetUserPassword(userA, newHash2); err != nil {
		t.Fatal(err)
	}
	uA, hashA, ok, err = d.GetUserAuthFull(userA)
	if err != nil || !ok || hashA != newHash2 || uA.TokenVersion != 3 {
		t.Fatalf("GetUserAuthFull after SetUserPassword: u=%+v hash=%q ok=%v err=%v", uA, hashA, ok, err)
	}

	// BumpUserTokenVersion bumps token_version (3 -> 4) and returns sql.ErrNoRows for missing user.
	newVer, err := d.BumpUserTokenVersion(userA)
	if err != nil || newVer != 4 {
		t.Fatalf("BumpUserTokenVersion=%d err=%v, want 4, nil", newVer, err)
	}
	uA, err = d.GetUser(userA)
	if err != nil || uA == nil || uA.TokenVersion != 4 {
		t.Fatalf("GetUser after BumpUserTokenVersion: u=%+v err=%v", uA, err)
	}
	if ver, err := d.BumpUserTokenVersion("nonexistent_"+suffix); !errors.Is(err, sql.ErrNoRows) || ver != 0 {
		t.Fatalf("BumpUserTokenVersion missing user: ver=%d err=%v, want 0, sql.ErrNoRows", ver, err)
	}

	if _, err := d.UpdateUser("nonexistent_"+suffix, UserUpdatePatch{Notes: &notes}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateUser missing user err=%v, want sql.ErrNoRows", err)
	}

	ownersBefore, err := d.CountEnabledOwners()
	if err != nil {
		t.Fatal(err)
	}
	createdOwn, err := d.CreateUserFull(UserCreateInput{
		Username:     ownerU,
		PasswordHash: "hash-own",
		Role:         "owner",
		Enabled:      true,
	})
	if err != nil || !createdOwn {
		t.Fatalf("CreateUserFull owner: created=%v err=%v", createdOwn, err)
	}
	ownersAfter, err := d.CountEnabledOwners()
	if err != nil || ownersAfter != ownersBefore+1 {
		t.Fatalf("CountEnabledOwners=%d want %d err=%v", ownersAfter, ownersBefore+1, err)
	}

	createdB, err := d.CreateUserFull(UserCreateInput{
		Username:     userB,
		PasswordHash: "hash-b",
		Role:         "user",
		Enabled:      true,
		Permissions:  []string{},
	})
	if err != nil || !createdB {
		t.Fatalf("CreateUserFull userB: created=%v err=%v", createdB, err)
	}
	uB, err := d.GetUser(userB)
	if err != nil || uB == nil || len(uB.Permissions) != 0 {
		t.Fatalf("explicit empty permissions should stay empty: u=%+v err=%v", uB, err)
	}

	// Verify ListUsersDetail gives owners AllPermissions() and populates TokenVersion.
	details, err := d.ListUsersDetail()
	if err != nil {
		t.Fatal(err)
	}
	foundOwner := false
	foundUserA := false
	for _, du := range details {
		if du.Username == ownerU {
			foundOwner = true
			if !reflect.DeepEqual(du.Permissions, AllPermissions()) || du.TokenVersion != 1 {
				t.Fatalf("owner detail=%+v, want AllPermissions() and token_version=1", du)
			}
		}
		if du.Username == userA {
			foundUserA = true
			if du.TokenVersion != 4 {
				t.Fatalf("userA detail token_version=%d, want 4", du.TokenVersion)
			}
		}
	}
	if !foundOwner || !foundUserA {
		t.Fatalf("ListUsersDetail missing expected users: foundOwner=%v foundUserA=%v", foundOwner, foundUserA)
	}

	// Verify admin audit logs: RecordAdminAudit + ListAdminAudit filters, ordering, pagination, non-nil shapes.
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM admin_audit_logs WHERE target=$1`, userA)
	})
	if err := d.RecordAdminAudit(ownerU, "user.create", userA, nil, "10.0.0.1"); err != nil {
		t.Fatalf("RecordAdminAudit(1): %v", err)
	}
	if err := d.RecordAdminAudit(ownerU, "user.update", userA, map[string]any{"field": "role", "note": "promo_" + suffix}, "10.0.0.2"); err != nil {
		t.Fatalf("RecordAdminAudit(2): %v", err)
	}
	if err := d.RecordAdminAudit(userB, "session.revoke", userA, map[string]any{"reason": "forced"}, "10.0.0.3"); err != nil {
		t.Fatalf("RecordAdminAudit(3): %v", err)
	}

	allAudit, total, err := d.ListAdminAudit(AdminAuditFilter{Target: userA})
	if err != nil {
		t.Fatalf("ListAdminAudit(all): %v", err)
	}
	if total != 3 || len(allAudit) != 3 {
		t.Fatalf("ListAdminAudit(all): len=%d total=%d, want 3, 3", len(allAudit), total)
	}
	if !(allAudit[0].ID > allAudit[1].ID && allAudit[1].ID > allAudit[2].ID) {
		t.Fatalf("ListAdminAudit not ordered by id DESC: ids=%d,%d,%d", allAudit[0].ID, allAudit[1].ID, allAudit[2].ID)
	}
	if allAudit[0].Action != "session.revoke" || allAudit[0].Actor != userB || allAudit[0].IP != "10.0.0.3" || allAudit[0].Detail["reason"] != "forced" {
		t.Fatalf("unexpected newest audit row: %+v", allAudit[0])
	}
	if allAudit[2].Action != "user.create" || allAudit[2].Detail == nil || len(allAudit[2].Detail) != 0 {
		t.Fatalf("nil detail should hydrate as non-nil empty map: %+v", allAudit[2])
	}

	pageAudit, pageTotal, err := d.ListAdminAudit(AdminAuditFilter{Target: userA, Limit: 2, Offset: 1})
	if err != nil {
		t.Fatalf("ListAdminAudit(page): %v", err)
	}
	if pageTotal != 3 || len(pageAudit) != 2 || pageAudit[0].ID != allAudit[1].ID || pageAudit[1].ID != allAudit[2].ID {
		t.Fatalf("ListAdminAudit(page) mismatch: total=%d rows=%+v", pageTotal, pageAudit)
	}

	filteredAudit, filteredTotal, err := d.ListAdminAudit(AdminAuditFilter{Actor: ownerU, Action: "user.update", Target: userA})
	if err != nil {
		t.Fatalf("ListAdminAudit(actor+action): %v", err)
	}
	if filteredTotal != 1 || len(filteredAudit) != 1 || filteredAudit[0].ID != allAudit[1].ID {
		t.Fatalf("ListAdminAudit(actor+action) mismatch: total=%d rows=%+v", filteredTotal, filteredAudit)
	}

	queryAudit, queryTotal, err := d.ListAdminAudit(AdminAuditFilter{Target: userA, Query: "PROMO_" + strings.ToUpper(suffix)})
	if err != nil {
		t.Fatalf("ListAdminAudit(query): %v", err)
	}
	if queryTotal != 1 || len(queryAudit) != 1 || queryAudit[0].ID != allAudit[1].ID {
		t.Fatalf("ListAdminAudit(query) mismatch: total=%d rows=%+v", queryTotal, queryAudit)
	}

	emptyAudit, emptyTotal, err := d.ListAdminAudit(AdminAuditFilter{Target: "missing_target_" + suffix})
	if err != nil {
		t.Fatalf("ListAdminAudit(empty): %v", err)
	}
	if emptyAudit == nil || len(emptyAudit) != 0 || emptyTotal != 0 {
		t.Fatalf("ListAdminAudit(empty): rows=%#v total=%d, want non-nil empty slice and total=0", emptyAudit, emptyTotal)
	}

	// Verify exploration optimizations: ClaimNextIntent, LatestActivityForIntents, ApplyStampOps, SetIntentBlockedReason.
	expID, err := d.CreateExploration("opt-test", "verify db optimizations")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	es := d.Exploration(expID)

	lowID, err := es.AddIntent(map[string]any{"summary": "low"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	highID, err := es.AddIntent(map[string]any{"summary": "high"}, 10, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := es.ClaimNextIntent("work#1")
	if err != nil || claimed == nil || claimed.ID != highID || claimed.State != "running" || claimed.Owner != "work#1" {
		t.Fatalf("ClaimNextIntent(1)=%+v err=%v, want id=%d", claimed, err, highID)
	}
	claimed2, err := es.ClaimNextIntent("work#2")
	if err != nil || claimed2 == nil || claimed2.ID != lowID {
		t.Fatalf("ClaimNextIntent(2)=%+v err=%v, want id=%d", claimed2, err, lowID)
	}
	claimedNone, err := es.ClaimNextIntent("work#3")
	if err != nil || claimedNone != nil {
		t.Fatalf("ClaimNextIntent(empty)=%+v err=%v, want nil, nil", claimedNone, err)
	}

	// LatestActivityForIntents skips thinking/usage and returns latest per node.
	if _, err := es.AppendActivity(Activity{NodeID: &highID, Worker: "work#1", Kind: "text", Summary: "first"}); err != nil {
		t.Fatal(err)
	}
	resID, err := es.AppendActivity(Activity{NodeID: &highID, Worker: "work#1", Kind: "result", Summary: "final"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := es.AppendActivity(Activity{NodeID: &highID, Worker: "work#1", Kind: "usage", Summary: "ignore"}); err != nil {
		t.Fatal(err)
	}
	latest, err := es.LatestActivityForIntents([]int64{highID, lowID})
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != 1 || latest[highID] == nil || latest[highID].ID != resID || latest[highID].Summary != "final" {
		t.Fatalf("LatestActivityForIntents=%+v, want highID->%d", latest, resID)
	}
	emptyLatest, err := es.LatestActivityForIntents(nil)
	if err != nil || len(emptyLatest) != 0 {
		t.Fatalf("LatestActivityForIntents(nil)=%+v err=%v", emptyLatest, err)
	}

	// ApplyStampOps batches set and clear.
	if err := es.ApplyStampOps([]StampOp{
		{ID: highID, Set: true, Round: 7},
		{ID: lowID, Set: true, Round: 7},
	}); err != nil {
		t.Fatal(err)
	}
	stamps, err := es.ColdStamps()
	if err != nil || stamps[highID] == nil || *stamps[highID] != 7 || stamps[lowID] == nil || *stamps[lowID] != 7 {
		t.Fatalf("after set ColdStamps=%+v err=%v", stamps, err)
	}
	if err := es.ApplyStampOps([]StampOp{{ID: lowID, Set: false}}); err != nil {
		t.Fatal(err)
	}
	stamps, err = es.ColdStamps()
	if err != nil || stamps[highID] == nil || *stamps[highID] != 7 || stamps[lowID] != nil {
		t.Fatalf("after clear ColdStamps=%+v err=%v", stamps, err)
	}

	// SetIntentBlockedReason bumps content_version and refuses to clobber done intents.
	versionsBefore, err := es.ContentVersions()
	if err != nil {
		t.Fatal(err)
	}
	if err := es.SetIntentBlockedReason(highID, IntentBlockedLLMQuota); err != nil {
		t.Fatal(err)
	}
	versionsAfter, err := es.ContentVersions()
	if err != nil {
		t.Fatal(err)
	}
	if versionsAfter[highID] != versionsBefore[highID]+1 {
		t.Fatalf("content_version=%d, want %d", versionsAfter[highID], versionsBefore[highID]+1)
	}
	if err := es.SetIntentState(lowID, "done"); err != nil {
		t.Fatal(err)
	}
	if err := es.SetIntentBlockedReason(lowID, "should_not_clobber"); err != nil {
		t.Fatal(err)
	}
	doneNode, err := es.GetNode(lowID)
	if err != nil || doneNode == nil || doneNode.State != "done" || doneNode.BlockedReason != "" {
		t.Fatalf("SetIntentBlockedReason clobbered done intent: %+v err=%v", doneNode, err)
	}
}
