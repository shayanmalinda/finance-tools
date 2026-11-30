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
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// BudgetLineNeeded is the notification type of the "needs a budget line" email.
const BudgetLineNeeded = "travelBudgetLineNeeded"

// BudgetSettings are the addresses and links the travel budget email uses.
type BudgetSettings struct {
	// Recipients (BUDGET_LINE_RECIPIENTS) are the To; no CC.
	Recipients []string
	// AppBaseURL is the One WSO2 base URL for the action link.
	AppBaseURL string
}

// BudgetLineTrip is the trip the email names.
type BudgetLineTrip struct {
	JobNumber string
	// Year is the budget year of the trip (0: no year in the link).
	Year           int
	TravellerName  string
	TravellerEmail string
	Country        string
	// StartDate and EndDate are YYYY-MM-DD.
	StartDate      string
	EndDate        string
	Engagement     string
	AllocationType string
}

// BudgetLineNeededMessage asks the travel budget owner to choose a line for a
// trip the system could not place, using the generic finance template.
func BudgetLineNeededMessage(s BudgetSettings, t BudgetLineTrip) Message {
	link := strings.TrimRight(s.AppBaseURL, "/") + "/finance/engagement-app/travel-budgets/needs-a-line?job=" + url.QueryEscape(t.JobNumber)
	if t.Year > 0 {
		link += "&year=" + strconv.Itoa(t.Year)
	}
	details := detailsSection("Trip",
		row{"Job Number", t.JobNumber},
		personRow("Traveller", t.TravellerName, t.TravellerEmail),
		row{"Destination", t.Country},
		row{"Dates", dateRange(t.StartDate, t.EndDate)},
		row{"Engagement", t.Engagement},
		row{"Allocation Type", t.AllocationType})
	return Message{
		App:        AppTravel,
		To:         append([]string{}, s.Recipients...),
		Subject:    subjectFor("Budget Line Needed", t.JobNumber, tripName(t.TravellerName, t.Country)),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         "Budget Line Needed",
			"description":   "This travel request could not be matched to a travel budget line. Please choose one so its cost counts against the right budget.",
			"greeting_name": "Travel Budget Owner",
			"reason":        "You are receiving this because you choose budget lines for travel requests the system cannot place.",
			"action_label":  "Choose Budget Line",
			"action_link":   link,
			"details_html":  details,
		},
		NotificationType: BudgetLineNeeded,
		ReferenceID:      t.JobNumber,
		Audience:         Audience{To: []string{"the travel budget owner"}},
	}
}

// Notification types of the budget approval emails.
const (
	BudgetApprovalNeeded = "travelBudgetApprovalNeeded"
	BudgetApproved       = "travelBudgetApproved"
	BudgetRejected       = "travelBudgetRejected"
)

// BudgetApprovalSettings are the addresses and links of the approval emails.
type BudgetApprovalSettings struct {
	AppBaseURL string
	// TravelGroup is the Travel Team address, as the allocation email uses it.
	// AllocationsGroup stands in when it is blank, as there.
	TravelGroup      string
	AllocationsGroup string
}

// BudgetApprovalTrip is the trip an approval email names.
type BudgetApprovalTrip struct {
	BudgetLineTrip
	// Line is the budget line, the USD figures are the line's and the typical
	// cost of this trip (nil when unknown).
	Line        string
	BudgetUSD   *float64
	SpentUSD    *float64
	UpcomingUSD *float64
	LeftUSD     *float64
	TypicalUSD  *float64
	// TravellerTeam is the traveller's team from HR, EngagementID and
	// EngagementName and Customer split what Engagement joins, AllocatedBy is
	// who allocated.
	TravellerTeam  string
	EngagementID   string
	EngagementName string
	Customer       string
	AllocatedBy    string
	// AssignedBy (name) and AssignedByEmail are set when the line was assigned
	// after the allocation, from the Needs a Budget Line list or the trip page.
	AssignedBy      string
	AssignedByEmail string
	// AfterRejection: the line was changed after the owners rejected the trip.
	// PreviousLine and RejectionReason say what was rejected and why.
	AfterRejection  bool
	PreviousLine    string
	RejectionReason string
	// Owners are the To. Allocator is the CC. AgentEmails are the people of
	// the assigned travel agency, copied on a decision.
	Owners      []string
	Allocator   string
	AgentEmails []string
	// Decider and Reason describe a decision.
	Decider string
	Reason  string
}

func budgetUSD(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("USD %s", strconv.FormatFloat(*v, 'f', 2, 64))
}

// budgetOverBy is how far the typical cost of the trip goes past what is left (0 when it fits or is unknown).
func budgetOverBy(t BudgetApprovalTrip) float64 {
	if t.TypicalUSD == nil || t.LeftUSD == nil || *t.TypicalUSD <= *t.LeftUSD {
		return 0
	}
	return *t.TypicalUSD - *t.LeftUSD
}

// budgetApprovalDetails is everything an owner needs to decide without opening the app.
func budgetApprovalDetails(t BudgetApprovalTrip) string {
	eng := joinNonEmpty(" ", t.EngagementID, t.EngagementName)
	if eng == "" {
		eng = t.Engagement
	}
	rows := []row{
		{"Job Number", t.JobNumber},
		personRow("Traveller", t.TravellerName, t.TravellerEmail),
		{"Team", t.TravellerTeam},
		{"Destination", t.Country},
		{"Dates", dateRange(t.StartDate, t.EndDate)},
		{"Engagement", eng},
		{"Customer", t.Customer},
		{"Allocation Type", t.AllocationType},
		{"Allocated By", t.AllocatedBy},
	}
	out := detailsSection("Trip", rows...) +
		detailsSection("Budget",
			row{"Budget Line", t.Line},
			row{"Budget", budgetUSD(t.BudgetUSD)},
			row{"Spent", budgetUSD(t.SpentUSD)},
			row{"Upcoming Trips (estimate)", budgetUSD(t.UpcomingUSD)},
			row{"Left", budgetUSD(t.LeftUSD)},
			row{"Typical Cost of This Trip", budgetUSD(t.TypicalUSD)})
	if over := budgetOverBy(t); over > 0 {
		out += detailsSection("Over Budget", row{"Note", "This trip would go over by " + budgetUSD(&over) + "."})
	}
	return out
}

// budgetCC lists the addresses once, leaving out blanks and the To.
func budgetCC(to []string, addrs ...string) []string {
	cc := []string{}
	for _, a := range addrs {
		if a = strings.TrimSpace(a); a != "" && !slices.Contains(to, a) && !slices.Contains(cc, a) {
			cc = append(cc, a)
		}
	}
	return cc
}

// BudgetApprovalNeededMessage asks the owners of a trip's line to approve it.
// To: the owners. CC: the allocator.
func BudgetApprovalNeededMessage(s BudgetApprovalSettings, t BudgetApprovalTrip) Message {
	link := strings.TrimRight(s.AppBaseURL, "/") + "/finance/engagement-app/approvals/travel-budgets?job=" + url.QueryEscape(t.JobNumber)
	to := append([]string{}, t.Owners...)
	subject := subjectFor("Budget Approval Needed", t.JobNumber, tripName(t.TravellerName, t.Country))
	desc := "This travel request needs your approval against the " + t.Line + " budget line. Any one owner of the line can approve or reject it. Travel booking waits for the decision."
	team := strings.TrimSpace(s.TravelGroup)
	if team == "" {
		team = strings.TrimSpace(s.AllocationsGroup)
	}
	var cc []string
	switch {
	case t.AfterRejection:
		subject = "[Engagement App] Budget Approval Needed: line changed after rejection by " + t.AssignedBy
		desc = t.AssignedBy + " changed this travel request to the " + t.Line + " budget line after the owners of " + t.PreviousLine + " rejected it."
		if t.RejectionReason != "" {
			desc += " The reason was: " + t.RejectionReason + "."
		}
		desc += " Any one owner of the new line can approve or reject it. Travel booking waits for the decision."
		cc = budgetCC(to, t.Allocator, t.AssignedByEmail, team)
	case t.AssignedBy != "":
		// The line was assigned after the allocation.
		subject = "[Engagement App] Budget Approval Needed: line assigned by " + t.AssignedBy
		desc = t.AssignedBy + " assigned this travel request to the " + t.Line + " budget line. It had no budget line before. Any one owner of the line can approve or reject it. Travel booking waits for the decision."
	}
	if over := budgetOverBy(t); over > 0 {
		desc += " This trip would go over by " + budgetUSD(&over) + "."
	}
	if cc == nil {
		cc = budgetCC(to, t.Allocator, t.AssignedByEmail)
	}
	return Message{
		App:        AppTravel,
		To:         to,
		CC:         cc,
		Subject:    subject,
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         "Budget Approval Needed",
			"description":   html.EscapeString(desc),
			"greeting_name": "Budget Owner",
			"reason":        "You are receiving this because you own this travel budget line, or because you are copied on it.",
			"action_label":  "Approve or Reject",
			"action_link":   link,
			"details_html":  budgetApprovalDetails(t),
		},
		NotificationType: BudgetApprovalNeeded,
		ReferenceID:      t.JobNumber,
		Audience:         Audience{To: []string{"the budget owners"}, CC: []string{"the allocator", "the person who assigned the line"}},
	}
}

// BudgetDecisionMessage tells everyone involved that a trip was approved or
// rejected. To: the owners, so co-owners know it is handled. CC: the allocator,
// the Travel Team and the assigned travel agent's people.
func BudgetDecisionMessage(s BudgetApprovalSettings, t BudgetApprovalTrip, approved bool) Message {
	team := strings.TrimSpace(s.TravelGroup)
	if team == "" {
		team = strings.TrimSpace(s.AllocationsGroup)
	}
	to := append([]string{}, t.Owners...)
	cc := budgetCC(to, append([]string{t.Allocator, team}, t.AgentEmails...)...)
	title, kind, label, desc := "Budget Approved", BudgetApproved, "View Travel Request", ""
	details := budgetApprovalDetails(t)
	link := TravelActionLink(s.AppBaseURL, t.JobNumber, "info")
	if approved {
		desc = "This travel request was approved against the " + t.Line + " budget line. You can now arrange travel."
	} else {
		title, kind, label = "Budget Rejected", BudgetRejected, "Choose Another Budget Line"
		desc = "This travel request was rejected for the " + t.Line + " budget line. Do not book travel. The allocator can choose another budget line on the travel request."
		details += detailsSection("Decision", row{"Reason", t.Reason})
	}
	if t.Decider != "" {
		details += detailsSection("Decided By", row{"Owner", t.Decider})
	}
	return Message{
		App:        AppTravel,
		To:         to,
		CC:         cc,
		Subject:    subjectFor(title, t.JobNumber, tripName(t.TravellerName, t.Country)),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         title,
			"description":   html.EscapeString(desc),
			"greeting_name": "Budget Owner",
			"reason":        "You are receiving this because you own this travel budget line, or because you are copied on it.",
			"action_label":  label,
			"action_link":   link,
			"details_html":  details,
		},
		NotificationType: kind,
		ReferenceID:      t.JobNumber,
		Audience: Audience{To: []string{"the budget owners"},
			CC: []string{"the allocator", "the travel team", "the assigned travel agent"}},
	}
}
