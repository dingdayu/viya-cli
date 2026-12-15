package plan

import (
	"strings"
	"testing"
)

func diamondPlan() Plan {
	return Plan{
		Kind: Kind, Version: Version, Name: "tfl-diamond", MaxParallel: 2,
		Tasks: []Task{
			{ID: "prepare", Program: Program{File: "sas/prepare.sas"}},
			{ID: "table", Needs: []string{"prepare"}, Program: Program{File: "sas/table.sas"},
				Outputs: []Output{{Name: "t-table", Storage: "shared", Path: "out/table.pdf"}}},
			{ID: "listing", Needs: []string{"prepare"}, Program: Program{File: "sas/listing.sas"},
				Outputs: []Output{{Name: "t-listing", Storage: "shared", Path: "out/listing.pdf"}}},
			{ID: "qc", Needs: []string{"table", "listing"}, Program: Program{File: "sas/qc.sas"}},
		},
	}
}

func TestBuildGraphDiamond(t *testing.T) {
	plan := diamondPlan()
	if issues := Validate(plan); HasErrors(issues) {
		t.Fatalf("valid plan rejected: %v", issues)
	}
	graph, err := BuildGraph(plan.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{"prepare", "listing", "table", "qc"}
	if strings.Join(graph.Order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("order = %v, want %v", graph.Order, wantOrder)
	}
	if len(graph.Levels) != 3 {
		t.Fatalf("levels = %v, want 3 levels", graph.Levels)
	}
	if got := graph.Levels[1]; strings.Join(got, ",") != "listing,table" {
		t.Fatalf("level 1 = %v", got)
	}
	if len(graph.Edges) != 4 {
		t.Fatalf("edges = %v, want 4", graph.Edges)
	}
}

func TestArrayOrderIsNotADependency(t *testing.T) {
	plan := Plan{Kind: Kind, Version: Version, Name: "order", MaxParallel: 1, Tasks: []Task{
		{ID: "second", Program: Program{File: "b.sas"}},
		{ID: "first", Program: Program{File: "a.sas"}},
	}}
	graph, err := BuildGraph(plan.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Levels) != 1 || len(graph.Levels[0]) != 2 {
		t.Fatalf("independent tasks must share one level, got %v", graph.Levels)
	}
	if len(graph.Edges) != 0 {
		t.Fatalf("array order created edges: %v", graph.Edges)
	}
}

func TestGraphRejectsCyclesAndBadNeeds(t *testing.T) {
	cases := []struct {
		name  string
		tasks []Task
		want  string
	}{
		{"unknown", []Task{{ID: "a", Needs: []string{"ghost"}, Program: Program{File: "a.sas"}}}, "unknown task"},
		{"self", []Task{{ID: "a", Needs: []string{"a"}, Program: Program{File: "a.sas"}}}, "depends on itself"},
		{"cycle", []Task{
			{ID: "a", Needs: []string{"b"}, Program: Program{File: "a.sas"}},
			{ID: "b", Needs: []string{"a"}, Program: Program{File: "b.sas"}},
		}, "dependency cycle"},
		{"duplicate", []Task{
			{ID: "a", Program: Program{File: "a.sas"}},
			{ID: "a", Program: Program{File: "b.sas"}},
		}, "duplicate task id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildGraph(tc.tasks)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateRejectsOutputConflict(t *testing.T) {
	plan := Plan{Kind: Kind, Version: Version, Name: "conflict", MaxParallel: 1, Tasks: []Task{
		{ID: "a", Program: Program{File: "a.sas"}, Outputs: []Output{{Name: "one", Storage: "shared", Path: "out/result.pdf"}}},
		{ID: "b", Program: Program{File: "b.sas"}, Outputs: []Output{{Name: "two", Storage: "shared", Path: "out/result.pdf"}}},
	}}
	issues := Validate(plan)
	found := false
	for _, issue := range issues {
		if issue.Severity == "error" && strings.Contains(issue.Message, "conflicts with") {
			found = true
		}
	}
	if !found {
		t.Fatalf("output conflict not reported: %v", issues)
	}
}

func TestValidateRejectsOutputOverProgram(t *testing.T) {
	plan := Plan{Kind: Kind, Version: Version, Name: "overwrite", MaxParallel: 1, Tasks: []Task{
		{ID: "a", Program: Program{Storage: "shared", Path: "programs/a.sas"}},
		{ID: "b", Program: Program{File: "b.sas"}, Outputs: []Output{{Name: "x", Storage: "shared", Path: "programs/a.sas"}}},
	}}
	issues := Validate(plan)
	found := false
	for _, issue := range issues {
		if strings.Contains(issue.Message, "conflicts with program a") {
			found = true
		}
	}
	if !found {
		t.Fatalf("output over program not reported: %v", issues)
	}
}

func TestSharedSessionRequiresOrdering(t *testing.T) {
	unordered := Plan{Kind: Kind, Version: Version, Name: "shared", MaxParallel: 2, Defaults: Defaults{Session: "work"}, Tasks: []Task{
		{ID: "table", Program: Program{File: "t.sas"}},
		{ID: "listing", Program: Program{File: "l.sas"}},
	}}
	if !HasErrors(Validate(unordered)) {
		t.Fatal("unordered shared-session tasks must be rejected")
	}

	ordered := unordered
	ordered.Tasks = []Task{
		{ID: "table", Program: Program{File: "t.sas"}},
		{ID: "listing", Needs: []string{"table"}, Program: Program{File: "l.sas"}},
	}
	if issues := Validate(ordered); HasErrors(issues) {
		t.Fatalf("ordered shared session rejected: %v", issues)
	}
}

func TestValidateProgramSources(t *testing.T) {
	base := Plan{Kind: Kind, Version: Version, Name: "sources", MaxParallel: 1}
	cases := []struct {
		program Program
		want    string
	}{
		{Program{}, "needs file"},
		{Program{File: "a.sas", Storage: "shared", Path: "a.sas"}, "exactly one source"},
		{Program{Storage: "shared"}, "storage and path"},
		{Program{Storage: "shared", Path: "/pubdata/a.sas"}, "relative"},
		{Program{Storage: "shared", Path: `C:\project\a.sas`}, "drive letter"},
		{Program{Storage: "shared", Path: `\\server\share\a.sas`}, "UNC"},
	}
	for _, tc := range cases {
		plan := base
		plan.Tasks = []Task{{ID: "a", Program: tc.program}}
		issues := Validate(plan)
		found := false
		for _, issue := range issues {
			if strings.Contains(issue.Message, tc.want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("program %+v: issues %v do not contain %q", tc.program, issues, tc.want)
		}
	}
}

func TestValidateVersionKindAndQC(t *testing.T) {
	plan := diamondPlan()
	plan.Version = 2
	plan.Kind = "workflow"
	plan.Defaults.QC = "sometimes"
	issues := Validate(plan)
	for _, want := range []string{"unsupported compute-plan version 2", `kind must be "compute-plan"`, "unsupported qc policy"} {
		found := false
		for _, issue := range issues {
			if strings.Contains(issue.Message, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %q in %v", want, issues)
		}
	}
}

func TestParseJSONAndYAML(t *testing.T) {
	yamlDoc := `kind: compute-plan
version: 1
name: mini
maxParallel: 1
tasks:
  - id: prepare
    program:
      file: prepare.sas
    outputs:
      - name: table
        storage: shared
        path: out/table.pdf
        verify: reference
`
	jsonDoc := `{"$schema":"../compute-plan.schema.json","kind":"compute-plan","version":1,"name":"mini","maxParallel":1,
	  "tasks":[{"id":"prepare","program":{"file":"prepare.sas"},
	  "outputs":[{"name":"table","storage":"shared","path":"out/table.pdf","verify":"reference"}]}]}`

	yamlPlan, issues, err := Parse("plan.yaml", []byte(yamlDoc))
	if err != nil || HasErrors(issues) {
		t.Fatalf("yaml: %v %v", err, issues)
	}
	jsonPlan, issues, err := Parse("plan.json", []byte(jsonDoc))
	if err != nil || HasErrors(issues) {
		t.Fatalf("json: %v %v", err, issues)
	}
	if yamlPlan.Tasks[0].ID != jsonPlan.Tasks[0].ID || yamlPlan.Name != jsonPlan.Name {
		t.Fatalf("yaml/json differ: %+v %+v", yamlPlan, jsonPlan)
	}
	if len(yamlPlan.Tasks[0].Variables) != 0 {
		t.Fatal("unexpected variables")
	}
}

func TestParseRejectsOldWorkflowShape(t *testing.T) {
	content := []byte("version: 1\nname: old\nsteps:\n  - file: a.sas\n")
	_, _, err := Parse("old.yaml", content)
	if err == nil || !strings.Contains(err.Error(), "steps") {
		t.Fatalf("old workflow keys must be rejected, got %v", err)
	}
}

func TestValidateRejectsInputOutputAndCaseAliasConflicts(t *testing.T) {
	plan := Plan{Kind: Kind, Version: Version, Name: "conflict", MaxParallel: 1, Tasks: []Task{
		{ID: "a", Program: Program{File: "a.sas"}, Outputs: []Output{{Name: "one", Storage: "shared", Path: "Out/result.pdf"}}},
		{ID: "b", Program: Program{File: "b.sas"}, Inputs: []Input{{Name: "in", Storage: "shared", Path: "out/result.pdf"}}},
		{ID: "c", Program: Program{File: "c.sas"}, Outputs: []Output{{Name: "two", Storage: "shared", Path: "data/input.csv"}}, Inputs: []Input{{Name: "in", Storage: "shared", Path: "data/input.csv"}}},
	}}
	issues := Validate(plan)
	foundCaseAlias, foundSelf := false, false
	for _, issue := range issues {
		if issue.Severity == "error" && strings.Contains(strings.ToLower(issue.Message), "out/result.pdf conflicts with input b/in") {
			foundCaseAlias = true
		}
		if issue.Severity == "error" && strings.Contains(issue.Message, "output data/input.csv conflicts with input c/in") {
			foundSelf = true
		}
	}
	if !foundCaseAlias || !foundSelf {
		t.Fatalf("conflicts not reported: %v", issues)
	}
}

func TestValidateDuplicateNeeds(t *testing.T) {
	plan := Plan{Kind: Kind, Version: Version, Name: "dup", MaxParallel: 1, Tasks: []Task{
		{ID: "a", Program: Program{File: "a.sas"}},
		{ID: "b", Needs: []string{"a", "a"}, Program: Program{File: "b.sas"}},
	}}
	issues := Validate(plan)
	found := false
	for _, issue := range issues {
		if strings.Contains(issue.Message, "duplicate need") {
			found = true
		}
	}
	if !found {
		t.Fatalf("duplicate need not reported: %v", issues)
	}
}
