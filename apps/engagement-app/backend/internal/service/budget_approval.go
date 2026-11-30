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
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// Budget owner approval. A trip on a line that requires approval needs the
// approval of any one owner of the line (its holderEmails). A line never
// requires approval without an owner.

const (
	budgetApprovalOwnerFirst = "Add an owner before turning approval on."
	budgetApprovalKeepOwner  = "Add another owner or turn off approval first."
	budgetReasonMax          = 500
)

// budgetListStates validates the Budget filter of the Travel Requests and
// Allocations lists. It applies only while travel budgets are on and to a
// caller who may view budgets, else it is ignored (old clients unaffected).
func budgetListStates(p domain.Perms, on bool, in []string) ([]string, error) {
	if !on || len(in) == 0 || !budgetView(p) {
		return nil, nil
	}
	var out []string
	for _, v := range in {
		switch v {
		case "notSet", "pending", "approved", "rejected", "noApproval":
			out = append(out, v)
		default:
			return nil, budgetBad("budget must be notSet, pending, approved, rejected or noApproval.")
		}
	}
	return out, nil
}

// budgetHoldMessage is what a travel agent is told while a trip is held.
func budgetHoldMessage(hold string) string {
	if hold == domain.BudgetHoldNoLine {
		return "This travel request has no budget line yet, so it cannot be updated."
	}
	if hold == domain.BudgetApprovalRejected {
		return "The budget for this travel request was rejected, so it cannot be updated."
	}
	return "This travel request is waiting for budget approval, so it cannot be updated yet."
}

// budgetAssignMessage is what the Travel Team is told when assigning a Travel
// Agent to a held trip.
func budgetAssignMessage(hold string) string {
	if hold == domain.BudgetHoldNoLine {
		return "This trip has no budget line yet. Set its budget line first."
	}
	if hold == domain.BudgetApprovalRejected {
		return "This trip's budget was rejected. Choose another budget line first."
	}
	return "This trip is waiting for budget approval. Assign a Travel Agent once it is approved."
}

// budgetOwns reports whether addr is one of the line's owners.
func budgetOwns(l engagemententity.BudgetLine, addr string) bool {
	for _, e := range l.HolderEmails {
		if strings.EqualFold(e, addr) {
			return true
		}
	}
	return false
}

// requiresApproval is the line's switch, but never without an owner: a line
// that somehow has the switch on and no owner needs no approval (logged).
func requiresApproval(ctx context.Context, l engagemententity.BudgetLine) bool {
	if !l.ApprovalRequired {
		return false
	}
	if len(l.HolderEmails) == 0 {
		slog.WarnContext(ctx, "budget line requires approval but has no owner: no approval needed", "line", l.Code)
		return false
	}
	return true
}

// checkApprovalOwners is the one rule: the switch needs at least one owner.
func checkApprovalOwners(required bool, owners int, removing bool) error {
	if !required || owners > 0 {
		return nil
	}
	if removing {
		return budgetBad(budgetApprovalKeepOwner)
	}
	return budgetBad(budgetApprovalOwnerFirst)
}

// allLines is every line of every year, retired ones too.
func (s *BudgetService) allLines(ctx context.Context) ([]engagemententity.BudgetLine, error) {
	years, err := s.years(ctx)
	if err != nil {
		return nil, err
	}
	var out []engagemententity.BudgetLine
	for _, y := range years {
		ls, err := s.lines(ctx, y.Year)
		if err != nil {
			return nil, err
		}
		out = append(out, ls...)
	}
	return out, nil
}

// IsOwner reports whether email owns an Active budget line (false when the
// lines cannot be read).
func (s *BudgetService) IsOwner(ctx context.Context, addr string) bool {
	lines, err := s.allLines(ctx)
	if err != nil {
		slog.WarnContext(ctx, "budget owner check failed", "err", err)
		return false
	}
	for _, l := range lines {
		if l.Status == domain.BudgetLineActive && budgetOwns(l, addr) {
			return true
		}
	}
	return false
}

// canDecide: an owner of the line, or a person in both super admin groups.
func canDecide(p domain.Perms, l engagemententity.BudgetLine) bool {
	return bothSuperAdmins(p) || budgetOwns(l, p.Email)
}

func approvalView(tb engagemententity.BudgetTrip) *domain.BudgetApprovalView {
	if tb.ApprovalStatus == nil || *tb.ApprovalStatus == "" {
		return nil
	}
	return &domain.BudgetApprovalView{Status: *tb.ApprovalStatus, Reason: tb.ApprovalReason, DecidedBy: tb.ApprovalDecidedBy, DecidedAt: tb.ApprovalDecidedAt}
}

// mayChooseAfterRejection: once a trip is Rejected, anyone who may allocate its
// engagement (Allocations 6, 16 or 21 and the per-type rule) may pick another line.
func (s *BudgetService) mayChooseAfterRejection(ctx context.Context, p domain.Perms, tb engagemententity.BudgetTrip) bool {
	if allocStr(tb.ApprovalStatus) != domain.BudgetApprovalRejected || !p.Alloc.Any(6, 16, 21) || tb.EngagementID == nil {
		return false
	}
	eng, err := s.entity.AllocationEngagement(ctx, *tb.EngagementID)
	if err != nil {
		slog.WarnContext(ctx, "budget: engagement not read for the allocate check", "job", tb.JobNumber, "err", err)
		return false
	}
	return allocCanAllocate(p, eng.EngagementTypeID)
}

// budgetFigures are the line's figures and the typical cost of a trip, shown in
// the emails and the list. Each is nil when it cannot be read.
type budgetFigures struct{ budget, spent, upcoming, left, typical *float64 }

func (s *BudgetService) lineFigures(ctx context.Context, year, lineID int, country *string) (f budgetFigures) {
	if sum, err := s.yearSummary(ctx, year); err == nil {
		for _, l := range sum.Lines {
			if l.LineID == lineID {
				b, sp, up, left := l.BudgetUSD, l.SpentUSD, l.CommittedUSD, l.LeftUSD
				f.budget, f.spent, f.upcoming, f.left = &b, &sp, &up, &left
			}
		}
	} else {
		slog.WarnContext(ctx, "budget approval: figures not read", "year", year, "err", err)
	}
	if typ, err := s.typical(ctx); err == nil {
		if usd, basis, _ := typ.forCountry(budgetCountry(country)); basis != budgetBasisNone {
			f.typical = &usd
		}
	}
	return f
}

// Approvals lists the trips waiting for the caller's approval (or decided
// recently). The caller sees the lines they own, a super admin of both apps all.
func (s *BudgetService) Approvals(ctx context.Context, p domain.Perms, decided bool, limit, offset int) (domain.BudgetApprovalPage, error) {
	out := domain.BudgetApprovalPage{Items: []domain.BudgetApprovalItem{}}
	lines, err := s.allLines(ctx)
	if err != nil {
		return out, err
	}
	admin := bothSuperAdmins(p)
	byID := make(map[int]engagemententity.BudgetLine, len(lines))
	ids := []int{}
	for _, l := range lines {
		byID[l.ID] = l
		if budgetOwns(l, p.Email) {
			ids = append(ids, l.ID)
		}
	}
	out.Approver = admin || len(ids) > 0
	if !out.Approver {
		return out, nil
	}
	if admin {
		ids = nil
	}
	page, err := s.entity.BudgetApprovals(ctx, decided, ids, limit, offset)
	if err != nil {
		return out, err
	}
	out.Total = page.Total
	var addrs []string
	for _, t := range page.Items {
		addrs = append(addrs, allocStr(t.TravellerEmail), allocStr(t.AddedBy))
	}
	var people map[string]travelPerson
	if s.people != nil {
		people = s.people.many(ctx, addrs)
	}
	name := func(addr *string) *string { return people[strings.ToLower(strings.TrimSpace(allocStr(addr)))].Name }
	for _, t := range page.Items {
		v := approvalView(t)
		if v == nil || t.BudgetLineID == nil {
			continue
		}
		l := byID[*t.BudgetLineID]
		it := domain.BudgetApprovalItem{JobNumber: t.JobNumber, TravellerEmail: t.TravellerEmail, TravellerName: name(t.TravellerEmail),
			Country: t.Country, StartDate: t.StartDate, EndDate: t.EndDate, AllocationType: t.EngagementType, CustomerName: t.CustomerName,
			Line: &domain.BudgetLineRef{LineID: l.ID, Name: budgetLineName(l)}, AllocatorEmail: t.AddedBy, AllocatorName: name(t.AddedBy),
			Approval: *v, CanDecide: v.Status == domain.BudgetApprovalPending && canDecide(p, l)}
		if t.BudgetYear != nil && !decided {
			f := s.lineFigures(ctx, *t.BudgetYear, l.ID, t.Country)
			it.LeftUSD, it.TypicalCostUSD = f.left, f.typical
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// DecideApproval records the decision of an owner on a Pending trip. The
// entity applies it once: a second decision is a conflict and sends no email.
func (s *BudgetService) DecideApproval(ctx context.Context, p domain.Perms, jobNumber string, in domain.BudgetApprovalDecide) (domain.TripBudgetView, error) {
	none := domain.TripBudgetView{}
	decision, ok := map[string]string{"approved": domain.BudgetApprovalApproved, "rejected": domain.BudgetApprovalRejected}[strings.ToLower(strings.TrimSpace(in.Decision))]
	if !ok {
		return none, budgetBad("The decision must be Approved or Rejected.")
	}
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > budgetReasonMax {
		return none, budgetBad("The reason can have at most 500 characters.")
	}
	tb, err := s.entity.BudgetTrip(ctx, jobNumber)
	if allocUpstreamNotFound(err) {
		return none, &apierror.NotFoundError{Msg: "Travel request " + jobNumber + " was not found."}
	}
	if err != nil {
		return none, err
	}
	notPending := &apierror.ConflictError{Msg: "This travel request is not waiting for budget approval."}
	if tb.BudgetLineID == nil || allocStr(tb.ApprovalStatus) != domain.BudgetApprovalPending {
		return none, notPending
	}
	lines, err := s.allLines(ctx)
	if err != nil {
		return none, err
	}
	var line *engagemententity.BudgetLine
	for i := range lines {
		if lines[i].ID == *tb.BudgetLineID {
			line = &lines[i]
		}
	}
	if line == nil || !canDecide(p, *line) {
		return none, engagementForbidden()
	}
	d := engagemententity.BudgetApprovalDecision{Decision: decision, BudgetLineID: line.ID, DecidedBy: p.Email}
	if reason != "" {
		d.Reason = &reason
	}
	after, err := s.entity.DecideBudgetApproval(ctx, jobNumber, d)
	var up *apierror.UpstreamError
	if errors.As(err, &up) && up.StatusCode == http.StatusConflict {
		return none, notPending
	}
	if err != nil {
		return none, err
	}
	s.dropCache()
	s.sendApproval(ctx, map[string]string{domain.BudgetApprovalApproved: email.BudgetApproved, domain.BudgetApprovalRejected: email.BudgetRejected}[decision],
		s.approvalTrip(after, *line, p.Email, reason), line.ID, *after.BudgetYear)
	if v := s.viewOf(ctx, p, after); v != nil {
		return *v, nil
	}
	return domain.TripBudgetView{JobNumber: jobNumber, Source: domain.BudgetSourceNone, Approval: approvalView(after)}, nil
}

// approvalTrip is what the approval emails say about a trip on an entity row.
func (s *BudgetService) approvalTrip(tb engagemententity.BudgetTrip, l engagemententity.BudgetLine, decider, reason string) email.BudgetApprovalTrip {
	return email.BudgetApprovalTrip{
		BudgetLineTrip: email.BudgetLineTrip{JobNumber: tb.JobNumber, Year: l.Year, TravellerEmail: allocStr(tb.TravellerEmail),
			Country: allocStr(tb.Country), StartDate: allocStr(tb.StartDate), EndDate: allocStr(tb.EndDate),
			Engagement: strings.TrimSpace(allocStr(tb.EngagementID) + " " + allocStr(tb.CustomerName)), AllocationType: allocStr(tb.EngagementType)},
		EngagementID: allocStr(tb.EngagementID), Customer: allocStr(tb.CustomerName),
		Line: budgetLineName(l), Owners: l.HolderEmails, Allocator: allocStr(tb.AddedBy),
		Decider: decider, Reason: reason}
}

// teamOf is the traveller's department and team from HR, "" when unknown.
func (s *BudgetService) teamOf(ctx context.Context, addr string) string {
	h := s.travellerTeam(ctx, addr)
	if h == nil {
		return ""
	}
	return strings.Join(nonEmpty(h.Department, h.Team), " / ")
}

func nonEmpty(v ...string) []string {
	var out []string
	for _, x := range v {
		if strings.TrimSpace(x) != "" {
			out = append(out, x)
		}
	}
	return out
}

// nameOrEmail is a person's name from the people directory, else their email.
func (s *BudgetService) nameOrEmail(ctx context.Context, addr string) string {
	if n := engagementVal(s.people.get(ctx, addr).Name); n != "" {
		return n
	}
	return addr
}

// sendApproval sends one approval email in the background, so the request
// answers at once. kind is email.BudgetApprovalNeeded, BudgetApproved or BudgetRejected.
func (s *BudgetService) sendApproval(ctx context.Context, kind string, t email.BudgetApprovalTrip, lineID, year int) {
	if len(t.Owners) == 0 {
		slog.WarnContext(ctx, "budget approval email skipped: the line has no owner", "job", t.JobNumber, "kind", kind)
		return
	}
	goSafe(ctx, &s.bg, nil, func() {
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if s.people != nil && t.TravellerName == "" {
			t.TravellerName = engagementVal(s.people.get(mctx, t.TravellerEmail).Name)
		}
		country := t.Country
		f := s.lineFigures(mctx, year, lineID, &country)
		t.BudgetUSD, t.SpentUSD, t.UpcomingUSD, t.LeftUSD, t.TypicalUSD = f.budget, f.spent, f.upcoming, f.left, f.typical
		if t.TravellerTeam == "" {
			t.TravellerTeam = s.teamOf(mctx, t.TravellerEmail)
		}
		if t.EngagementID != "" && t.EngagementName == "" {
			if eng, err := s.entity.AllocationEngagement(mctx, t.EngagementID); err == nil {
				t.EngagementName = allocStr(eng.Title)
			}
		}
		if s.people != nil && t.AllocatedBy == "" && t.Allocator != "" {
			t.AllocatedBy = s.nameOrEmail(mctx, t.Allocator)
		}
		if s.people != nil && t.AssignedBy == "" && t.AssignedByEmail != "" {
			t.AssignedBy = s.nameOrEmail(mctx, t.AssignedByEmail)
		} else if t.AssignedBy == "" && t.AssignedByEmail != "" {
			t.AssignedBy = t.AssignedByEmail
		}
		set := email.BudgetApprovalSettings{AppBaseURL: s.opts.AppBaseURL, TravelGroup: s.opts.TravelGroup, AllocationsGroup: s.opts.AllocationsGroup}
		m := email.BudgetApprovalNeededMessage(set, t)
		if kind != email.BudgetApprovalNeeded {
			m = email.BudgetDecisionMessage(set, t, kind == email.BudgetApproved)
		}
		if err := s.mail.Send(mctx, m); err != nil {
			slog.ErrorContext(mctx, "budget approval email not sent", "job", t.JobNumber, "kind", kind, "err", err)
		}
	})
}

// ApprovalHold is Pending or Rejected while the trip's budget approval stops a
// travel agent from acting on it, and NoLine while a trip in a budget year has
// no budget line (no line, no booking). Else "". A trip outside every budget
// year, or a record that cannot be read, holds nothing.
func (s *BudgetService) ApprovalHold(ctx context.Context, jobNumber string) string {
	tb, err := s.entity.BudgetTrip(ctx, jobNumber)
	if err != nil {
		if !allocUpstreamNotFound(err) {
			slog.WarnContext(ctx, "budget approval hold not read", "job", jobNumber, "err", err)
		}
		return ""
	}
	if st := allocStr(tb.ApprovalStatus); st == domain.BudgetApprovalPending || st == domain.BudgetApprovalRejected {
		return st
	}
	if tb.BudgetLineID == nil && s.inBudgetYear(ctx, tb) {
		return domain.BudgetHoldNoLine
	}
	return ""
}

// inBudgetYear reports whether the trip has, or should have, a budget row: it
// carries a budget year, or its start date falls in one. Unreadable years fail open.
func (s *BudgetService) inBudgetYear(ctx context.Context, tb engagemententity.BudgetTrip) bool {
	if tb.BudgetYear != nil {
		return true
	}
	if tb.StartDate == nil {
		return false
	}
	years, err := s.years(ctx)
	if err != nil {
		slog.WarnContext(ctx, "budget hold: years not read", "job", tb.JobNumber, "err", err)
		return false
	}
	_, ok := budgetYearFor(years, *tb.StartDate)
	return ok
}

// ownedSummary is the summary cut down to the lines the caller owns, for
// owners without the Travel Team or Finance privileges. Unassigned spend and
// the Needs a Budget Line count are not theirs to see.
func ownedSummary(v *domain.BudgetSummary, email string) (domain.BudgetSummary, bool) {
	out := *v
	out.Lines = []domain.BudgetSummaryLine{}
	var tot domain.BudgetTotals
	for _, l := range v.Lines {
		for _, e := range l.HolderEmails {
			if strings.EqualFold(e, email) {
				out.Lines = append(out.Lines, l)
				tot.BudgetUSD += l.BudgetUSD
				tot.SpentUSD += l.SpentUSD
				tot.CommittedUSD += l.CommittedUSD
				break
			}
		}
	}
	tot.BudgetUSD, tot.SpentUSD, tot.CommittedUSD = dashboardRound(tot.BudgetUSD), dashboardRound(tot.SpentUSD), dashboardRound(tot.CommittedUSD)
	tot.LeftUSD = dashboardRound(tot.BudgetUSD - tot.SpentUSD - tot.CommittedUSD)
	tot.UsedPercent = budgetPercent(tot.SpentUSD, tot.CommittedUSD, tot.BudgetUSD)
	out.Totals, out.Unassigned, out.NeedsLineCount = tot, domain.BudgetUnassigned{}, 0
	return out, len(out.Lines) > 0
}
