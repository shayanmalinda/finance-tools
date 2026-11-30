// Copyright (c) 2026 WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied. See the License for the
// specific language governing permissions and limitations
// under the License.

package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// approvalFake: Sales EU (line 1) and Board (line 3) require approval and have
// owners. Sales APAC (line 2) has the switch on and no owner, so it needs none.
// TRV-1 is Pending on line 1, added by alloc@wso2.com.
func approvalFake() *budgetFake {
	f := summaryFake()
	f.lines[0].HolderEmails, f.lines[0].ApprovalRequired = []string{"owner1@wso2.com", "owner2@wso2.com"}, true
	f.lines[1].ApprovalRequired = true
	f.lines[2].HolderEmails, f.lines[2].ApprovalRequired = []string{"owner3@wso2.com"}, true
	one, year, pending := 1, 2027, "Pending"
	f.trips = map[string]engagemententity.BudgetTrip{"TRV-1": {JobNumber: "TRV-1", TravellerEmail: sp("jane@wso2.com"), Country: sp("Germany"),
		StartDate: sp("2027-04-01"), EndDate: sp("2027-04-05"), Status: sp("New"), EngagementID: sp(f.engagement.ID), EngagementType: sp("Pre-Sale"),
		BudgetYear: &year, BudgetLineID: &one, ApprovalStatus: &pending, AddedBy: sp("alloc@wso2.com"), AgentEmails: []string{"agent@acme.com", "owner1@wso2.com"}}}
	return f
}

func ownerPerms(addr string) domain.Perms {
	return domain.Perms{Email: addr, Alloc: domain.NewPrivilegeSet([]int{1}), Travel: domain.NewPrivilegeSet([]int{49})}
}

func allocatorPerms() domain.Perms {
	return domain.Perms{Email: "alloc@wso2.com", Alloc: domain.NewPrivilegeSet([]int{6, 16}), Travel: domain.NewPrivilegeSet(nil)}
}

func isBad(err error) bool { return errors.As(err, new(*apierror.ValidationError)) }

func isConflict(err error) bool {
	var ce *apierror.ConflictError
	return errors.As(err, &ce)
}

func TestBudgetApproval_AnyOneOwnerApprovesOnceAndEveryoneIsTold(t *testing.T) {
	f := approvalFake()
	snd := &allocFakeSender{}
	svc := newBudgetSvc(f, nil, snd, 0)
	ctx := context.Background()

	if _, err := svc.DecideApproval(ctx, ownerPerms("stranger@wso2.com"), "TRV-1", domain.BudgetApprovalDecide{Decision: "Approved"}); !isForbidden(err) {
		t.Fatalf("non-owner: %v, want 403", err)
	}
	v, err := svc.DecideApproval(ctx, ownerPerms("Owner2@wso2.com"), "TRV-1", domain.BudgetApprovalDecide{Decision: "approved"})
	if err != nil || v.Approval == nil || v.Approval.Status != "Approved" {
		t.Fatalf("approve: %+v, %v", v, err)
	}
	// The other owner finds it handled: a conflict, and no second email.
	if _, err := svc.DecideApproval(ctx, ownerPerms("owner1@wso2.com"), "TRV-1", domain.BudgetApprovalDecide{Decision: "Rejected"}); !isConflict(err) {
		t.Fatalf("second decision: %v, want 409", err)
	}
	svc.wait()
	if len(f.decisions) != 1 || len(snd.sent) != 1 {
		t.Fatalf("decisions %d, emails %d, want 1 each", len(f.decisions), len(snd.sent))
	}
	m := snd.sent[0]
	if m.NotificationType != email.BudgetApproved || strings.Join(m.To, ",") != "owner1@wso2.com,owner2@wso2.com" ||
		strings.Join(m.CC, ",") != "alloc@wso2.com,travel@example.com" ||
		!strings.Contains(m.Content["description"], "You can now arrange travel.") ||
		m.Content["action_link"] != "https://one.example/finance/engagement-app/travel-requests/TRV-1/info" {
		t.Errorf("approved email = To %v CC %v %v", m.To, m.CC, m.Content)
	}
}

func TestBudgetApproval_RejectKeepsTheTripAndTheAllocatorPicksAnotherLine(t *testing.T) {
	f := approvalFake()
	snd := &allocFakeSender{}
	svc := newBudgetSvc(f, nil, snd, 0)
	ctx := context.Background()

	// The allocator cannot change the line while the trip is only Pending.
	if _, err := svc.SetTripLine(ctx, allocatorPerms(), "TRV-1", ip(2)); !isForbidden(err) {
		t.Fatalf("allocator while pending: %v, want 403", err)
	}
	if _, err := svc.DecideApproval(ctx, ownerPerms("owner1@wso2.com"), "TRV-1", domain.BudgetApprovalDecide{Decision: "Rejected", Reason: " Over budget "}); err != nil {
		t.Fatal(err)
	}
	svc.wait()
	if f.trips["TRV-1"].Status == nil || *f.trips["TRV-1"].Status != "New" {
		t.Errorf("the trip was not kept: %+v", f.trips["TRV-1"].Status)
	}
	m := snd.sent[0]
	if m.NotificationType != email.BudgetRejected || strings.Join(m.CC, ",") != "alloc@wso2.com,travel@example.com" ||
		!strings.Contains(m.Content["details_html"], "Over budget") {
		t.Errorf("rejected email = CC %v %v", m.CC, m.Content)
	}
	// Someone else still cannot. The allocator can, now that it is Rejected.
	if _, err := svc.SetTripLine(ctx, ownerPerms("owner1@wso2.com"), "TRV-1", ip(2)); !isForbidden(err) {
		t.Fatalf("other person: %v, want 403", err)
	}
	// Someone else who may allocate the engagement can pick too: it is not tied to who allocated.
	// The per-type rule still applies: Allocations 16 alone cannot allocate a Paid engagement (needs 6).
	wrongType := domain.Perms{Email: "x@wso2.com", Alloc: domain.NewPrivilegeSet([]int{16}), Travel: domain.NewPrivilegeSet(nil)}
	if _, err := svc.SetTripLine(ctx, wrongType, "TRV-1", ip(3)); !isForbidden(err) {
		t.Fatalf("wrong allocate rule: %v, want 403", err)
	}
	other := domain.Perms{Email: "other@wso2.com", Alloc: domain.NewPrivilegeSet([]int{6}), Travel: domain.NewPrivilegeSet(nil)}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)
	if v, err := svc.SetTripLine(ctx, other, "TRV-1", ip(3)); err != nil || v.Approval == nil || v.Approval.Status != "Pending" {
		t.Fatalf("other allocator: %+v, %v", v, err)
	}
	svc.wait()
	// The rejection the change wipes goes to the audit trail, not to the log.
	if len(f.audits) != 1 || f.audits[0].Action != "budget_line_changed_after_rejection" || f.audits[0].EntityID != "TRV-1" ||
		f.audits[0].Metadata["reason"] != "Over budget" || f.audits[0].Metadata["rejectedBy"] != "owner1@wso2.com" || f.audits[0].Metadata["changedBy"] != "other@wso2.com" {
		t.Errorf("audit = %+v", f.audits)
	}
	if out := logs.String(); !strings.Contains(out, "TRV-1") || strings.Contains(out, "@") || strings.Contains(out, "Over budget") {
		t.Errorf("log carries more than the job and line ids: %s", out)
	}
	// The new line's owners are asked with the "changed after rejection" variant: the previous line and the reason, CC the allocator and the Travel Team.
	if len(snd.sent) != 2 || snd.sent[1].Subject != "[Engagement App] Budget Approval Needed: line changed after rejection by other@wso2.com" ||
		strings.Join(snd.sent[1].To, ",") != "owner3@wso2.com" || strings.Join(snd.sent[1].CC, ",") != "alloc@wso2.com,other@wso2.com,travel@example.com" ||
		!strings.Contains(snd.sent[1].Content["description"], "rejected it. The reason was: Over budget.") ||
		!strings.Contains(snd.sent[1].Content["description"], "owners of Sales: EU") {
		t.Fatalf("variant = %+v", snd.sent[1:])
	}
	// Back to Rejected. An allocator cannot clear the line, keep the same one, or move to a line that
	// needs no approval (Sales APAC has no owner): that would bypass the owners. The Travel Team can.
	tr := f.trips["TRV-1"]
	rejected := "Rejected"
	one := 1
	tr.ApprovalStatus, tr.BudgetLineID = &rejected, &one
	f.trips["TRV-1"] = tr
	if _, err := svc.SetTripLine(ctx, allocatorPerms(), "TRV-1", nil); !isBad(err) {
		t.Errorf("allocator clearing: %v, want 400", err)
	}
	if _, err := svc.SetTripLine(ctx, allocatorPerms(), "TRV-1", ip(1)); !isBad(err) {
		t.Errorf("allocator same line: %v, want 400", err)
	}
	if _, err := svc.SetTripLine(ctx, allocatorPerms(), "TRV-1", ip(2)); !isForbidden(err) || !strings.Contains(err.Error(), "Ask the Travel Team to choose a line that needs no approval.") {
		t.Errorf("allocator to a no-approval line: %v, want 403", err)
	}
	if f.trips["TRV-1"].ApprovalStatus == nil || *f.trips["TRV-1"].ApprovalStatus != "Rejected" {
		t.Errorf("a refused change altered the trip: %+v", f.trips["TRV-1"].ApprovalStatus)
	}
	v, err := svc.SetTripLine(ctx, budgetPerms(1), "TRV-1", ip(2))
	if err != nil || v.Approval != nil {
		t.Fatalf("Travel Team: %+v, %v", v, err)
	}
	svc.wait()
	if len(snd.sent) != 2 {
		t.Errorf("emails = %d, want the rejection and the variant only", len(snd.sent))
	}
}

func TestBudgetApproval_ChangingTheLineStartsANewApprovalAndAsksItsOwnersOnce(t *testing.T) {
	f := approvalFake()
	snd := &allocFakeSender{}
	svc := newBudgetSvc(f, nil, snd, 0)
	ctx := context.Background()
	team := budgetPerms(29)

	v, err := svc.SetTripLine(ctx, team, "TRV-1", ip(3))
	if err != nil || v.Approval == nil || v.Approval.Status != "Pending" {
		t.Fatalf("new line: %+v, %v", v, err)
	}
	// The same line again changes nothing and asks nobody.
	if _, err := svc.SetTripLine(ctx, team, "TRV-1", ip(3)); err != nil {
		t.Fatal(err)
	}
	svc.wait()
	if len(snd.sent) != 1 {
		t.Fatalf("emails = %d, want 1", len(snd.sent))
	}
	m := snd.sent[0]
	if m.NotificationType != email.BudgetApprovalNeeded || strings.Join(m.To, ",") != "owner3@wso2.com" || strings.Join(m.CC, ",") != "alloc@wso2.com" ||
		m.Content["action_link"] != "https://one.example/finance/engagement-app/approvals/travel-budgets?job=TRV-1" {
		t.Errorf("email = To %v CC %v %v", m.To, m.CC, m.Content)
	}
	// A line assigned to a trip that had none gets the "line assigned by" variant, copying the assigner.
	tr := f.trips["TRV-1"]
	tr.BudgetLineID, tr.ApprovalStatus = nil, nil
	f.trips["TRV-1"] = tr
	if _, err := svc.SetTripLine(ctx, team, "TRV-1", ip(1)); err != nil {
		t.Fatal(err)
	}
	svc.wait()
	if len(snd.sent) != 2 || snd.sent[1].Subject != "[Engagement App] Budget Approval Needed: line assigned by u@wso2.com" ||
		strings.Join(snd.sent[1].CC, ",") != "alloc@wso2.com,u@wso2.com" {
		t.Errorf("variant = %+v", snd.sent[1:])
	}
	// A line that needs none ends the approval.
	if v, err = svc.SetTripLine(ctx, team, "TRV-1", nil); err != nil || v.Approval != nil {
		t.Errorf("cleared: %+v, %v", v, err)
	}
}

func TestBudgetApproval_SuperAdminOfBothAppsMayDecide(t *testing.T) {
	f := approvalFake()
	svc := newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	if _, err := svc.DecideApproval(context.Background(), budgetAdminPerms(), "TRV-1", domain.BudgetApprovalDecide{Decision: "Approved"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideApproval(context.Background(), ownerPerms("owner1@wso2.com"), "TRV-404", domain.BudgetApprovalDecide{Decision: "Approved"}); err == nil {
		t.Error("unknown trip decided")
	}
	if _, err := svc.DecideApproval(context.Background(), budgetAdminPerms(), "TRV-1", domain.BudgetApprovalDecide{Decision: "Maybe"}); !isBad(err) {
		t.Errorf("bad decision: %v", err)
	}
}

func TestBudgetApproval_ListAndOwnerSummary(t *testing.T) {
	f := approvalFake()
	svc := newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	ctx := context.Background()

	pg, err := svc.Approvals(ctx, ownerPerms("owner2@wso2.com"), false, 50, 0)
	if err != nil || !pg.Approver || pg.Total != 1 || !pg.Items[0].CanDecide || pg.Items[0].Line.Name != "Sales: EU" ||
		pg.Items[0].AllocatorEmail == nil || pg.Items[0].LeftUSD == nil {
		t.Fatalf("owner list: %+v, %v", pg, err)
	}
	if pg, _ = svc.Approvals(ctx, ownerPerms("owner3@wso2.com"), false, 50, 0); pg.Total != 0 || !pg.Approver {
		t.Errorf("owner of another line sees %+v", pg)
	}
	if pg, _ = svc.Approvals(ctx, ownerPerms("stranger@wso2.com"), false, 50, 0); pg.Approver || len(pg.Items) != 0 {
		t.Errorf("stranger sees %+v", pg)
	}
	if pg, _ = svc.Approvals(ctx, budgetAdminPerms(), false, 50, 0); !pg.Approver || pg.Total != 1 {
		t.Errorf("admin sees %+v", pg)
	}
	if pg, _ = svc.Approvals(ctx, ownerPerms("owner1@wso2.com"), true, 50, 0); pg.Total != 0 {
		t.Errorf("decided before any decision: %+v", pg)
	}

	if !svc.IsOwner(ctx, "Owner3@wso2.com") || svc.IsOwner(ctx, "stranger@wso2.com") {
		t.Error("IsOwner is wrong")
	}

	// Owners read the summary of their own lines only.
	sum, err := svc.Summary(ctx, ownerPerms("owner3@wso2.com"), 2027)
	if err != nil || len(sum.Lines) != 1 || sum.Lines[0].Code != "GA_BOARD" || sum.Unassigned.SpentUSD != 0 || sum.NeedsLineCount != 0 || sum.Totals.BudgetUSD != 0 {
		t.Fatalf("owner summary: %+v, %v", sum, err)
	}
	if _, err := svc.Summary(ctx, ownerPerms("stranger@wso2.com"), 2027); !isForbidden(err) {
		t.Errorf("stranger summary: %v, want 403", err)
	}
	if full, err := svc.Summary(ctx, budgetPerms(35), 2027); err != nil || len(full.Lines) != 3 {
		t.Errorf("Travel 35 summary: %+v, %v", full, err)
	}
}

func TestBudgetApproval_OwnersAreRequiredWhenApprovalIsOn(t *testing.T) {
	f := approvalFake()
	svc := newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	ctx := context.Background()
	yes, no := true, false
	none, one := []string{}, []string{"o@wso2.com"}
	in := func(h *[]string, a *bool) domain.BudgetLineInput {
		return domain.BudgetLineInput{FunctionName: "Sales", SubFunction: "EU", Status: "Active", HolderEmails: h, ApprovalRequired: a}
	}
	// Removing the last owner while approval stays on is refused with the clear message.
	_, err := svc.UpdateLine(ctx, budgetAdminPerms(), 3, in(&none, nil))
	if !isBad(err) || !strings.Contains(err.Error(), "Add another owner or turn off approval first.") {
		t.Errorf("remove last owner: %v", err)
	}
	if _, err = svc.UpdateLine(ctx, budgetAdminPerms(), 1, in(nil, &yes)); err != nil {
		t.Errorf("approval on with owners: %v", err)
	}
	// Turning approval on for a line with no owner, or creating one so, is refused.
	if _, err = svc.UpdateLine(ctx, budgetAdminPerms(), 2, in(nil, &yes)); !isBad(err) || !strings.Contains(err.Error(), "Add an owner before turning approval on.") {
		t.Errorf("on without owner: %v", err)
	}
	// Owners removed together with approval turned off is fine.
	if _, err = svc.UpdateLine(ctx, budgetAdminPerms(), 3, in(&none, &no)); err != nil {
		t.Errorf("off and no owners: %v", err)
	}
	create := domain.BudgetLineInput{Year: 2027, Code: "X1", FunctionName: "Sales", SubFunction: "X", ApprovalRequired: &yes}
	if _, err = svc.CreateLine(ctx, budgetAdminPerms(), create); !isBad(err) {
		t.Errorf("create on without owner: %v", err)
	}
	create.HolderEmails = &one
	if _, err = svc.CreateLine(ctx, budgetAdminPerms(), create); err != nil {
		t.Errorf("create on with owner: %v", err)
	}
	// A line the entity reports as on without an owner reads as off.
	ls, _ := svc.Lines(ctx, budgetAdminPerms(), 2027, false)
	for _, l := range ls {
		if l.Code == "SALES_APAC" && l.ApprovalRequired {
			t.Errorf("a line with no owner reads as requiring approval")
		}
	}
}

// An allocation on a line that needs approval is saved Pending: its owners are
// asked (CC the allocator) and the Travel Team's confirmation email says so.
func TestBudgetApproval_AllocationOnAnApprovalLine(t *testing.T) {
	eng := allocTestEngagement(1)
	eng.StartDate, eng.EndDate = sp("2027-01-01"), sp("2027-12-31")
	ent := &allocFakeEntity{engagement: eng}
	bf := approvalFake()
	bsnd, asnd := &allocFakeSender{}, &allocFakeSender{}
	bs := newBudgetSvc(bf, nil, bsnd, 0)
	deps := allocTestDeps(ent, allocTestHR(), asnd)
	deps.Budgets = bs
	svc := NewAllocationService(deps)

	out, err := svc.Create(context.Background(), allocPerms(16), "E07201", budgetCreateReq(ip(1)))
	if err != nil {
		t.Fatal(err)
	}
	bs.wait()
	v, _ := out.Budget.(*domain.TripBudgetView)
	if v == nil || v.Approval == nil || v.Approval.Status != "Pending" {
		t.Fatalf("view = %+v", v)
	}
	if len(bsnd.sent) != 1 || bsnd.sent[0].NotificationType != email.BudgetApprovalNeeded ||
		strings.Join(bsnd.sent[0].To, ",") != "owner1@wso2.com,owner2@wso2.com" || strings.Join(bsnd.sent[0].CC, ",") != "mgr@wso2.com" {
		t.Errorf("approval email = %+v", bsnd.sent)
	}
	// The confirmation email goes to the Travel Team as today, with one more sentence.
	if len(asnd.sent) != 1 || strings.Join(asnd.sent[0].To, ",") != "travel@wso2.com" ||
		!strings.Contains(asnd.sent[0].Content["description"], "Arrange the travel. Travel booking waits for budget approval.") {
		t.Errorf("allocation email = %+v", asnd.sent)
	}

	// A line that needs no approval leaves the confirmation exactly as before.
	asnd.sent, bsnd.sent = nil, nil
	if _, err := svc.Create(context.Background(), allocPerms(16), "E07201", budgetCreateReq(ip(2))); err != nil {
		t.Fatal(err)
	}
	bs.wait()
	if len(bsnd.sent) != 0 || len(asnd.sent) != 1 || strings.Contains(asnd.sent[0].Content["description"], "budget approval") {
		t.Errorf("no approval: budget emails %d, allocation %+v", len(bsnd.sent), asnd.sent)
	}
}

func TestBudgetApproval_HoldWhilePendingOrRejected(t *testing.T) {
	f := approvalFake()
	svc := newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	ctx := context.Background()
	if h := svc.ApprovalHold(ctx, "TRV-1"); h != "Pending" {
		t.Errorf("pending hold = %q", h)
	}
	rej, ok := "Rejected", "Approved"
	tr := f.trips["TRV-1"]
	tr.ApprovalStatus = &rej
	f.trips["TRV-1"] = tr
	if h := svc.ApprovalHold(ctx, "TRV-1"); h != "Rejected" {
		t.Errorf("rejected hold = %q", h)
	}
	tr.ApprovalStatus = &ok
	f.trips["TRV-1"] = tr
	if h := svc.ApprovalHold(ctx, "TRV-1"); h != "" {
		t.Errorf("approved hold = %q", h)
	}
	tr.ApprovalStatus = nil
	f.trips["TRV-1"] = tr
	if h := svc.ApprovalHold(ctx, "TRV-1"); h != "" || svc.ApprovalHold(ctx, "TRV-404") != "" {
		t.Errorf("no approval holds %q", h)
	}
}

// No line, no booking: a trip in a budget year without a line is held, a trip
// outside every year (or with a line, or approved) is not.
func TestBudgetApproval_HoldWhenNoBudgetLine(t *testing.T) {
	f := approvalFake()
	svc := newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	ctx := context.Background()
	set := func(mut func(*engagemententity.BudgetTrip)) string {
		tr := f.trips["TRV-1"]
		tr.ApprovalStatus = nil
		mut(&tr)
		f.trips["TRV-1"] = tr
		return svc.ApprovalHold(ctx, "TRV-1")
	}
	// Row with a year and no line.
	if h := set(func(tr *engagemententity.BudgetTrip) { tr.BudgetLineID = nil }); h != "NoLine" {
		t.Errorf("row, no line = %q, want NoLine", h)
	}
	// No row, start date inside a budget year.
	if h := set(func(tr *engagemententity.BudgetTrip) { tr.BudgetLineID, tr.BudgetYear = nil, nil }); h != "NoLine" {
		t.Errorf("no row, in year = %q, want NoLine", h)
	}
	// No row, before the first budget year: as today.
	if h := set(func(tr *engagemententity.BudgetTrip) {
		tr.BudgetLineID, tr.BudgetYear, tr.StartDate = nil, nil, sp("2026-03-01")
	}); h != "" {
		t.Errorf("no row, before first year = %q, want none", h)
	}
	// A line is set and nothing is pending: free.
	if h := set(func(tr *engagemententity.BudgetTrip) { one := 1; tr.BudgetLineID = &one }); h != "" {
		t.Errorf("with line = %q, want none", h)
	}
}

// The Travel Team cannot assign the Travel Agent to a trip without a budget line (409).
func TestTravelAgentAssignmentNeedsBudgetLine(t *testing.T) {
	ctx := context.Background()
	f := newTravelFixture(travelTrip(domain.TravelStatusNew, nil))
	f.svc = NewTravelService(f.entity, travelFakeHR{}, f.mail, TravelOptions{Now: travelNow, Budgets: holdHooks{hold: domain.BudgetHoldNoLine}})
	_, err := f.svc.Update(ctx, travelTeam, "TRV-2026-10-1246", domain.TravelRequestUpdate{
		Status: travelP("In Progress"), Agency: travelP("Acorn Travels"), Visa: travelP("301")})
	if !travelIs[*apierror.ConflictError](err) || err.Error() != "This trip has no budget line yet. Set its budget line first." {
		t.Errorf("assign err = %v, want 409 no budget line", err)
	}
	// An already-assigned agent is held with a 403.
	agency := 2
	g := newTravelFixture(travelTrip(domain.TravelStatusInProgress, &agency))
	g.svc = NewTravelService(g.entity, travelFakeHR{}, g.mail, TravelOptions{Now: travelNow, Budgets: holdHooks{hold: domain.BudgetHoldNoLine}})
	onHold := domain.TravelStatusOnHold
	if _, err := g.svc.Update(ctx, travelAgent(), "TRV-2026-10-1246", domain.TravelRequestUpdate{Status: &onHold}); !travelIs[*apierror.ForbiddenError](err) {
		t.Errorf("agent err = %v, want 403", err)
	}
}

// The Budget filter of the lists applies only with budgets on and to people who may view budgets.
func TestBudgetListStates(t *testing.T) {
	in := []string{"pending", "notSet"}
	if got, err := budgetListStates(budgetPerms(35), true, in); err != nil || strings.Join(got, ",") != "pending,notSet" {
		t.Errorf("viewer: %v %v", got, err)
	}
	if got, _ := budgetListStates(budgetPerms(35), false, in); got != nil {
		t.Errorf("budgets off: %v", got)
	}
	if got, _ := budgetListStates(budgetPerms(4, 6), true, in); got != nil {
		t.Errorf("agent: %v", got)
	}
	if _, err := budgetListStates(budgetPerms(35), true, []string{"bogus"}); !isBad(err) {
		t.Errorf("unknown state: %v", err)
	}
}

// An allocation row shows its trip's budget approval, and the action to pick another line only
// to someone who may allocate it.
func TestAllocation_RowCarriesBudgetApproval(t *testing.T) {
	ent := &allocFakeEntity{engagement: allocTestEngagement(2)}
	deps := allocTestDeps(ent, allocTestHR(), &allocFakeSender{})
	deps.Budgets = newBudgetSvc(newBudgetFake(), nil, &allocFakeSender{}, 0)
	svc := NewAllocationService(deps).(*allocationService)
	rec := engagemententity.AllocationRecord{ID: "A1", Email: "jane@wso2.com", TravelRequests: []engagemententity.AllocationTravelRef{{JobNumber: "TRV-1", Status: sp("New"), ApprovalStatus: sp("Rejected")}}}
	a := svc.toAllocation(allocPerms(6), rec, 2, nil)
	if a.TravelRequest == nil || a.TravelRequest.BudgetApproval != "Rejected" || !a.TravelRequest.CanChooseBudgetLine {
		t.Errorf("allocator row = %+v", a.TravelRequest)
	}
	if a = svc.toAllocation(allocPerms(16), rec, 2, nil); a.TravelRequest.CanChooseBudgetLine {
		t.Errorf("wrong allocate rule can choose: %+v", a.TravelRequest)
	}
	rec.TravelRequests[0].ApprovalStatus = sp("Pending")
	if a = svc.toAllocation(allocPerms(6), rec, 2, nil); a.TravelRequest.BudgetApproval != "Pending" || a.TravelRequest.CanChooseBudgetLine {
		t.Errorf("pending row = %+v", a.TravelRequest)
	}
	// Budgets off: nothing about budgets.
	deps.Budgets = nil
	off := NewAllocationService(deps).(*allocationService)
	if a = off.toAllocation(allocPerms(6), rec, 2, nil); a.TravelRequest.BudgetApproval != "" {
		t.Errorf("budgets off row = %+v", a.TravelRequest)
	}
}
