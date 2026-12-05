package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"agu/internal/domain"
)

func TestAuthRBACAndInvites(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	p1, err := st.CreateProject(ctx, "BridgeSim", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.CreateProject(ctx, "SecretProj", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Admin creation & authentication
	admin, err := st.CreateUser(ctx, "Owner", "站长", "pass123456", domain.UserRoleAdmin)
	if err != nil || admin.Username != "owner" || admin.Role != domain.UserRoleAdmin {
		t.Fatalf("create admin failed: %+v err=%v", admin, err)
	}
	if _, err := st.AuthenticateUser(ctx, "owner", "wrongpass"); err != ErrInvalidCredentials {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	authAdmin, err := st.AuthenticateUser(ctx, "OWNER", "pass123456")
	if err != nil || authAdmin.ID != admin.ID {
		t.Fatalf("authenticate admin failed: %+v err=%v", authAdmin, err)
	}

	// Cannot disable or delete the last active admin
	dis := true
	if _, err := st.UpdateUser(ctx, admin.ID, nil, nil, &dis, nil); err != ErrLastAdmin {
		t.Fatalf("expected ErrLastAdmin when disabling last admin, got %v", err)
	}
	if err := st.DeleteUser(ctx, admin.ID); err != ErrLastAdmin {
		t.Fatalf("expected ErrLastAdmin when deleting last admin, got %v", err)
	}

	// 2. Sessions
	rawSes, err := st.CreateSession(ctx, admin.ID, "chrome", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	uFromSes, _, err := st.ResolveSession(ctx, rawSes)
	if err != nil || uFromSes.ID != admin.ID {
		t.Fatalf("resolve session failed: %+v err=%v", uFromSes, err)
	}
	_ = st.DeleteSession(ctx, rawSes)
	if _, _, err := st.ResolveSession(ctx, rawSes); err != ErrNotFound {
		t.Fatalf("expected session deleted, got err=%v", err)
	}

	// 3. One-time invite with project grants (member on p1, viewer on p2)
	inv, rawInv, err := st.CreateInvite(ctx, domain.UserRoleUser, []domain.InviteProjectGrant{
		{ProjectID: p1.ID, Role: domain.ProjectRoleMember},
		{ProjectID: p2.ID, Role: domain.ProjectRoleViewer},
	}, admin.ID, "前端搭档", 24*time.Hour)
	if err != nil || len(inv.Projects) != 2 || inv.Projects[0].ProjectName != "BridgeSim" {
		t.Fatalf("create invite failed: %+v err=%v", inv, err)
	}
	bob, err := st.AcceptInvite(ctx, rawInv, "bob", "小博", "bobpass99")
	if err != nil || bob.Role != domain.UserRoleUser {
		t.Fatalf("accept invite failed: %+v err=%v", bob, err)
	}
	// Invite cannot be reused
	if _, err := st.AcceptInvite(ctx, rawInv, "eve", "小伊", "evepass99"); err != ErrInviteInvalid {
		t.Fatalf("expected reused invite to fail, got %v", err)
	}

	r1, _ := st.ProjectRoleForUser(ctx, p1.ID, bob.ID)
	r2, _ := st.ProjectRoleForUser(ctx, p2.ID, bob.ID)
	if r1 != domain.ProjectRoleMember || r2 != domain.ProjectRoleViewer {
		t.Fatalf("unexpected project roles: p1=%q p2=%q", r1, r2)
	}

	// 4. ActivitySummary aggregation
	th, err := st.CreateThread(ctx, p1.ID, domain.ThreadSession, "", "测试活动汇总", domain.ModeWork)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = st.UpsertActivity(ctx, ActivityInput{ProjectID: p1.ID, ThreadID: th.ID, ExternalID: "a1", Kind: "read", Title: "读 main.go", Status: "done"})
	_, _, _ = st.UpsertActivity(ctx, ActivityInput{ProjectID: p1.ID, ThreadID: th.ID, ExternalID: "a2", Kind: "command", Title: "跑单测", Status: "running"})
	sum, err := st.SummarizeActivities(ctx, th.ID)
	if err != nil || sum.Total != 2 || sum.Read != 1 || sum.Command != 1 || sum.Running != 1 || sum.LatestTitle != "跑单测" {
		t.Fatalf("unexpected activity summary: %+v err=%v", sum, err)
	}
}
