package trust

import (
	"reflect"
	"testing"
)

func proofFixture() (FeatureMap, []DriverSpec) {
	m := FeatureMap{Features: []MappedFeature{
		{Name: "rsvp", Specs: []string{"odd/tasks/party.md#S1", "odd/tasks/party.md#S2"}, Drivers: []string{"web", "api"}},
		{Name: "other", Specs: []string{"odd/tasks/party.md#S4"}, Drivers: []string{"other"}},
	}}
	drivers := []DriverSpec{
		{Name: "web", Kind: DriverPlaywright},
		{Name: "api", Kind: DriverHTTP},
		{Name: "other", Kind: DriverCommand},
	}
	return m, drivers
}

func TestProveSpecsNeedsAPassingCaseThatNamesTheSpec(t *testing.T) {
	m, drivers := proofFixture()
	results := []DriverResult{
		{Name: "web", Kind: DriverPlaywright, Passed: true, Cases: []CaseResult{
			{Name: "S1: guest confirms RSVP", Passed: true},
			{Name: "[S1] guest sees the confirmation", Passed: true},
			{Name: "S2: guest declines", Skipped: true},
			{Name: "S3: guest list", Passed: true},
		}},
		{Name: "api", Kind: DriverHTTP, Passed: true, Cases: []CaseResult{{Name: "create the party", Passed: true}}},
		// other proves S2 by name, but no feature links it to S2.
		{Name: "other", Kind: DriverCommand, Passed: true, Cases: []CaseResult{{Name: "S2: declines", Passed: true}, {Name: "S4: works", Passed: true}}},
	}

	proofs := ProveSpecs("odd/tasks/party.md", []string{"S1", "S2", "S3", "S4"}, m, drivers, results, UnprovenSpecs{})

	want := []SpecProof{
		{ID: "S1", ProvenBy: []DriverProof{{Name: "web", Kind: DriverPlaywright, Cases: []string{"S1: guest confirms RSVP", "[S1] guest sees the confirmation"}}}},
		{ID: "S2"},
		{ID: "S3"},
		{ID: "S4", ProvenBy: []DriverProof{{Name: "other", Kind: DriverCommand, Cases: []string{"S4: works"}}}},
	}
	if !reflect.DeepEqual(proofs, want) {
		t.Fatalf("proofs = %#v\nwant %#v", proofs, want)
	}
	if proofs[1].Covered() || proofs[2].Covered() {
		t.Fatal("a skipped case or a driver no feature links to the spec proved it")
	}
}

func TestProveSpecsIgnoresAResultOfAnotherKindOrAFailedDriver(t *testing.T) {
	m, drivers := proofFixture()
	results := []DriverResult{
		{Name: "web", Kind: DriverCommand, Passed: true, Cases: []CaseResult{{Name: "S1: x", Passed: true}}},
		{Name: "api", Kind: DriverHTTP, Passed: false, Cases: []CaseResult{{Name: "S2: x", Passed: true}, {Name: "S2: y"}}},
	}

	proofs := ProveSpecs("odd/tasks/party.md", []string{"S1", "S2"}, m, drivers, results, UnprovenSpecs{})

	if proofs[0].Covered() || proofs[1].Covered() {
		t.Fatalf("proofs = %#v, want none", proofs)
	}
}

func TestProveSpecsDriverThatPassedWithoutNamedCasesProvesNothing(t *testing.T) {
	m, drivers := proofFixture()
	results := []DriverResult{{Name: "other", Kind: DriverCommand, Passed: true}}

	proofs := ProveSpecs("odd/tasks/party.md", []string{"S4"}, m, drivers, results, UnprovenSpecs{})

	if proofs[0].Covered() {
		t.Fatalf("proofs = %#v, want S4 unproven", proofs)
	}
}

func TestProveSpecsFallsBackToTheWrittenReason(t *testing.T) {
	m, drivers := proofFixture()
	unproven := UnprovenSpecs{Version: 1, Specs: []UnprovenSpec{{Spec: "odd/tasks/party.md#S3", Reason: " docs only "}}}

	proofs := ProveSpecs("odd/tasks/party.md", []string{"S3"}, m, drivers, nil, unproven)

	if !proofs[0].Covered() || proofs[0].Reason != "docs only" || len(proofs[0].ProvenBy) != 0 {
		t.Fatalf("proofs = %#v, want the written reason", proofs)
	}
}
