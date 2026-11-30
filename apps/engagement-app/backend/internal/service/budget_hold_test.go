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
	"strings"
	"testing"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// holdHooks is the budgets service as the travel service sees it, with a fixed hold.
type holdHooks struct {
	BudgetHooks
	hold string
}

func (h holdHooks) ApprovalHold(context.Context, string) string { return h.hold }

func (h holdHooks) TripView(context.Context, domain.Perms, string) *domain.TripBudgetView { return nil }

func agentOf(id int, p domain.Perms) domain.Perms {
	p.Agency = &domain.TravelAgency{ID: id, Name: "Agency"}
	return p
}

// A travel agent cannot update a trip that waits for budget approval or was
// rejected, and sees no actions. The Travel Team is not held.
func TestTravelAgentIsHeldWhileBudgetApprovalIsPendingOrRejected(t *testing.T) {
	ctx := context.Background()
	agency := 2
	onHold := domain.TravelStatusOnHold
	for _, hold := range []string{"Pending", "Rejected"} {
		f := newTravelFixture(travelTrip(domain.TravelStatusInProgress, &agency))
		f.svc = NewTravelService(f.entity, travelFakeHR{}, f.mail, TravelOptions{Now: travelNow, Budgets: holdHooks{hold: hold}})
		_, err := f.svc.Update(ctx, travelAgent(), "TRV-2026-10-1246", domain.TravelRequestUpdate{Status: &onHold})
		if !travelIs[*apierror.ForbiddenError](err) || !strings.Contains(err.Error(), "budget") {
			t.Errorf("%s: agent update err = %v, want a budget 403", hold, err)
		}
		d, err := f.svc.Get(ctx, travelAgent(), "TRV-2026-10-1246")
		if err != nil || d.BudgetHold != hold || d.Actions != (domain.TravelRequestActions{}) {
			t.Errorf("%s: agent detail = hold %q actions %+v, err %v", hold, d.BudgetHold, d.Actions, err)
		}
		// The Travel Team is not held.
		if _, err := f.svc.Update(ctx, travelTeam, "TRV-2026-10-1246", domain.TravelRequestUpdate{Status: &onHold}); err != nil {
			t.Errorf("%s: team update: %v", hold, err)
		}
	}
	// Nothing held: the agent acts and keeps their actions.
	f := newTravelFixture(travelTrip(domain.TravelStatusInProgress, &agency))
	f.svc = NewTravelService(f.entity, travelFakeHR{}, f.mail, TravelOptions{Now: travelNow, Budgets: holdHooks{}})
	if d, err := f.svc.Get(ctx, travelAgent(), "TRV-2026-10-1246"); err != nil || d.BudgetHold != "" || !d.Actions.AddInvoice {
		t.Errorf("not held: %+v, %v", d.Actions, err)
	}
	if _, err := f.svc.Update(ctx, travelAgent(), "TRV-2026-10-1246", domain.TravelRequestUpdate{Status: &onHold}); err != nil {
		t.Errorf("not held update: %v", err)
	}
}

// An agent cannot add invoices or per diems to a held trip. Others can.
func TestFinanceAgentCannotAddWhileBudgetApprovalHolds(t *testing.T) {
	ctx := context.Background()
	rows := []domain.InvoiceCreate{{InvoiceNumber: "A1", Month: "Nov", CostType: "Air Ticket", Amount: 10, Currency: "USD"}}
	agent := agentOf(4, perms("agent@acme.com", 18, 26, 31))
	for _, hold := range []string{"Pending", "Rejected"} {
		s, _ := newFin(&finEntity{trip: openTrip()}, nil)
		s.entity = addEntity{&finEntity{trip: openTrip()}}
		s.BudgetHold = func(context.Context, string) string { return hold }
		if _, err := s.AddInvoices(ctx, agent, job, rows); !isForbidden(err) {
			t.Errorf("%s: agent invoices: %v, want 403", hold, err)
		}
		if _, err := s.AddPerDiem(ctx, agent, job, domain.PerDiemCreate{}); !isForbidden(err) {
			t.Errorf("%s: agent per diem: %v, want 403", hold, err)
		}
		if _, err := s.AddInvoices(ctx, perms("tt@wso2.com", 31), job, rows); err != nil {
			t.Errorf("%s: team invoices: %v", hold, err)
		}
	}
	s, _ := newFin(&finEntity{trip: openTrip()}, nil)
	s.entity = addEntity{&finEntity{trip: openTrip()}}
	s.BudgetHold = func(context.Context, string) string { return "" }
	if _, err := s.AddInvoices(ctx, agent, job, rows); err != nil {
		t.Errorf("not held: %v", err)
	}
}

// The Travel Team cannot assign or change the Travel Agent while the budget
// approval is Pending or Rejected (409), and can once it is approved or absent.
func TestTravelAgentAssignmentWaitsForBudgetApproval(t *testing.T) {
	ctx := context.Background()
	for hold, want := range map[string]string{
		"Pending":  "This trip is waiting for budget approval. Assign a Travel Agent once it is approved.",
		"Rejected": "This trip's budget was rejected. Choose another budget line first.",
	} {
		f := newTravelFixture(travelTrip(domain.TravelStatusNew, nil))
		f.svc = NewTravelService(f.entity, travelFakeHR{}, f.mail, TravelOptions{Now: travelNow, Budgets: holdHooks{hold: hold}})
		_, err := f.svc.Update(ctx, travelTeam, "TRV-2026-10-1246", domain.TravelRequestUpdate{
			Status: travelP("In Progress"), Agency: travelP("Acorn Travels"), Visa: travelP("301")})
		if !travelIs[*apierror.ConflictError](err) || err.Error() != want {
			t.Errorf("%s: assign err = %v, want 409 %q", hold, err, want)
		}
	}
	f := newTravelFixture(travelTrip(domain.TravelStatusNew, nil))
	f.svc = NewTravelService(f.entity, travelFakeHR{}, f.mail, TravelOptions{Now: travelNow, Budgets: holdHooks{}})
	if _, err := f.svc.Update(ctx, travelTeam, "TRV-2026-10-1246", domain.TravelRequestUpdate{
		Status: travelP("In Progress"), Agency: travelP("Acorn Travels"), Visa: travelP("301")}); err != nil {
		t.Errorf("not held assign: %v", err)
	}
}
