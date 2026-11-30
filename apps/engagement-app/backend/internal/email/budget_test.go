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

package email

import (
	"html"
	"strings"
	"testing"
)

func TestBudgetLineNeededMessage(t *testing.T) {
	s := BudgetSettings{Recipients: []string{"owner@example.com"}, AppBaseURL: "https://one.wso2.com/"}
	trip := BudgetLineTrip{JobNumber: "TRV-2027-01-0042", TravellerName: "Jane <Doe>", TravellerEmail: "jane@example.com",
		Country: "Sri Lanka", StartDate: "2027-01-18", EndDate: "2027-01-22", Engagement: "E06405 Acme & Sons", AllocationType: "Pre-Sale Engagement"}
	trip.Year = 2027
	m := BudgetLineNeededMessage(s, trip)
	if m.App != AppTravel || m.TemplateID != FinanceTemplate || m.NotificationType != "travelBudgetLineNeeded" ||
		m.ReferenceID != trip.JobNumber || len(m.To) != 1 || m.To[0] != "owner@example.com" || len(m.CC) != 0 ||
		m.Subject != "[Engagement App] Budget Line Needed: TRV-2027-01-0042 Jane <Doe> to Sri Lanka" ||
		m.Content["title"] != "Budget Line Needed" || m.Content["greeting_name"] != "Travel Budget Owner" ||
		m.Content["action_label"] != "Choose Budget Line" ||
		m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/travel-budgets/needs-a-line?job=TRV-2027-01-0042&year=2027" ||
		len(m.Audience.To) != 1 || m.Audience.To[0] != "the travel budget owner" {
		t.Errorf("message = %+v", m)
	}
	for k, v := range m.Content {
		if k != "details_html" && k != "action_link" && strings.Contains(v, ";") {
			t.Errorf("%s has a semicolon: %q", k, v)
		}
	}
	page := renderMessage(t, m)
	for _, want := range []string{"Jane &lt;Doe&gt;", "Acme &amp; Sons", "Pre-Sale Engagement", "18&#8211;22 Jan 2027", "Hi Travel Budget Owner,", "Choose Budget Line"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// The link is escaped for a job number that is not a plain id.
	trip.JobNumber = "A B&C"
	if got := BudgetLineNeededMessage(s, trip).Content["action_link"]; !strings.HasSuffix(got, "?job=A+B%26C&year=2027") {
		t.Errorf("action_link = %q", got)
	}
}

func approvalTrip() BudgetApprovalTrip {
	left := 45249.9
	return BudgetApprovalTrip{BudgetLineTrip: BudgetLineTrip{JobNumber: "TRV-2027-01-0042", TravellerName: "Jane Doe", TravellerEmail: "jane@example.com",
		Country: "Sri Lanka", StartDate: "2027-01-18", EndDate: "2027-01-22", Engagement: "E1 Acme", AllocationType: "Pre-Sale Engagement"},
		Line: "R&D: Choreo Cloud", LeftUSD: &left, Owners: []string{"o1@example.com", "o2@example.com"}, Allocator: "alloc@example.com",
		AgentEmails: []string{"agent@example.com", "o1@example.com"}, Decider: "o1@example.com", Reason: "Over budget"}
}

func TestBudgetApprovalNeededMessage(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com/", TravelGroup: "travel@example.com"}
	m := BudgetApprovalNeededMessage(s, approvalTrip())
	if m.NotificationType != BudgetApprovalNeeded || m.TemplateID != FinanceTemplate ||
		strings.Join(m.To, ",") != "o1@example.com,o2@example.com" || strings.Join(m.CC, ",") != "alloc@example.com" ||
		m.Subject != "[Engagement App] Budget Approval Needed: TRV-2027-01-0042 Jane Doe to Sri Lanka" ||
		m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/approvals/travel-budgets?job=TRV-2027-01-0042" {
		t.Errorf("message = %+v", m)
	}
	for k, v := range m.Content {
		if k != "details_html" && k != "action_link" && strings.Contains(html.UnescapeString(v), ";") {
			t.Errorf("%s has a semicolon: %q", k, v)
		}
	}
	page := renderMessage(t, m)
	for _, want := range []string{"R&amp;D: Choreo Cloud", "USD 45249.90", "Approve or Reject"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// A decision goes to the owners and copies the allocator, the Travel Team and
// the agent's people, each once and never an owner twice.
func TestBudgetDecisionMessage_Recipients(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com", TravelGroup: "travel@example.com", AllocationsGroup: "alloc-team@example.com"}
	for name, approved := range map[string]bool{"approved": true, "rejected": false} {
		m := BudgetDecisionMessage(s, approvalTrip(), approved)
		if strings.Join(m.To, ",") != "o1@example.com,o2@example.com" ||
			strings.Join(m.CC, ",") != "alloc@example.com,travel@example.com,agent@example.com" {
			t.Errorf("%s: To %v CC %v", name, m.To, m.CC)
		}
		if m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/travel-requests/TRV-2027-01-0042/info" {
			t.Errorf("%s: link %q", name, m.Content["action_link"])
		}
	}
	a := BudgetDecisionMessage(s, approvalTrip(), true)
	if a.NotificationType != BudgetApproved || a.Content["title"] != "Budget Approved" || !strings.Contains(a.Content["description"], "You can now arrange travel.") {
		t.Errorf("approved = %+v", a)
	}
	r := BudgetDecisionMessage(s, approvalTrip(), false)
	if r.NotificationType != BudgetRejected || r.Content["title"] != "Budget Rejected" || !strings.Contains(renderMessage(t, r), "Over budget") {
		t.Errorf("rejected = %+v", r)
	}
	// No Travel Team address: the allocations team is copied, as in the allocation email.
	s.TravelGroup = ""
	if cc := strings.Join(BudgetDecisionMessage(s, approvalTrip(), true).CC, ","); cc != "alloc@example.com,alloc-team@example.com,agent@example.com" {
		t.Errorf("fallback CC = %s", cc)
	}
}

// The approval email carries everything an owner needs to decide, and says when the trip would go over.
func TestBudgetApprovalNeededMessage_FullDetailsAndOverBudget(t *testing.T) {
	tr := approvalTrip()
	budget, spent, up, left, typ := 60000.0, 40000.0, 15000.0, 5000.0, 7500.0
	tr.BudgetUSD, tr.SpentUSD, tr.UpcomingUSD, tr.LeftUSD, tr.TypicalUSD = &budget, &spent, &up, &left, &typ
	tr.TravellerTeam, tr.EngagementID, tr.EngagementName, tr.Customer, tr.AllocatedBy = "SALES / EU", "E1", "Acme Rollout", "Acme", "Alex Allocator"
	m := BudgetApprovalNeededMessage(BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com"}, tr)
	page := renderMessage(t, m)
	for _, want := range []string{"jane@example.com", "SALES / EU", "Sri Lanka", "E1 Acme Rollout", "Acme", "Pre-Sale Engagement", "Alex Allocator",
		"USD 60000.00", "USD 40000.00", "USD 15000.00", "USD 5000.00", "USD 7500.00", "This trip would go over by USD 2500.00.", "Approve or Reject"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if m.Subject != "[Engagement App] Budget Approval Needed: TRV-2027-01-0042 Jane Doe to Sri Lanka" {
		t.Errorf("subject = %q", m.Subject)
	}
	// Fits: no over budget line.
	typ = 100
	if strings.Contains(renderMessage(t, BudgetApprovalNeededMessage(BudgetApprovalSettings{AppBaseURL: "https://x"}, tr)), "would go over") {
		t.Error("over budget shown for a trip that fits")
	}
}

// A line assigned after the allocation has its own subject and wording, and copies the assigner.
func TestBudgetApprovalNeededMessage_LineAssignedAfterAllocation(t *testing.T) {
	tr := approvalTrip()
	tr.AssignedBy, tr.AssignedByEmail = "Tara Team", "tara@example.com"
	m := BudgetApprovalNeededMessage(BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com"}, tr)
	if m.Subject != "[Engagement App] Budget Approval Needed: line assigned by Tara Team" ||
		strings.Join(m.CC, ",") != "alloc@example.com,tara@example.com" ||
		!strings.Contains(m.Content["description"], "Tara Team assigned this travel request to the R&amp;D: Choreo Cloud budget line. It had no budget line before.") {
		t.Errorf("variant = %q CC %v %q", m.Subject, m.CC, m.Content["description"])
	}
}

func TestBudgetApprovalNeededMessage_LineChangedAfterRejection(t *testing.T) {
	tr := approvalTrip()
	tr.AfterRejection, tr.AssignedBy, tr.AssignedByEmail, tr.PreviousLine, tr.RejectionReason = true, "Alex", "alex@example.com", "Sales: EU", "Over budget"
	m := BudgetApprovalNeededMessage(BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com", TravelGroup: "travel@example.com"}, tr)
	if m.Subject != "[Engagement App] Budget Approval Needed: line changed after rejection by Alex" ||
		strings.Join(m.CC, ",") != "alloc@example.com,alex@example.com,travel@example.com" ||
		!strings.Contains(m.Content["description"], "after the owners of Sales: EU rejected it. The reason was: Over budget.") {
		t.Errorf("variant = %q CC %v %q", m.Subject, m.CC, m.Content["description"])
	}
	// The rejection email's button takes the allocator to the trip to choose again.
	r := BudgetDecisionMessage(BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com"}, approvalTrip(), false)
	if r.Content["action_label"] != "Choose Another Budget Line" || !strings.HasSuffix(r.Content["action_link"], "/travel-requests/TRV-2027-01-0042/info") {
		t.Errorf("rejected button = %q %q", r.Content["action_label"], r.Content["action_link"])
	}
}
