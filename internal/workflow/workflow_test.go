package workflow

import (
	"strings"
	"testing"

	"github.com/dingdayu/viya-cli/internal/plan"
)

func TestParseNormalizesWorkflowIntoSharedPlan(t *testing.T) {
	content := []byte(`kind: sas-workflow
version: 1
name: minimal-delivery
study:
  protocol: SYN-001
root: /pubdata/demo
inputs:
  - name: raw_visits
    path: raw/visits.csv
    snapshot: "2026-01-01"
    format: csv
steps:
  - id: prepare
    program: prepare.sas
    outputs:
      - name: analysis
        path: work/analysis.csv
        role: intermediate
      - name: report
        path: tfl/report.pdf
        deliver: local
  - id: qc
    program: qc.sas
    depends: [prepare.Failed]
    inputs:
      - name: analysis
        from: prepare.analysis
    outputs:
      - name: qc
        path: tfl/qc.csv
acceptance:
  required:
    - prepare.report
`)
	normalized, manifest, doc, issues, err := Parse("workflow.yaml", content)
	if err != nil {
		t.Fatalf("Parse error = %v", err)
	}
	if plan.HasErrors(issues) {
		t.Fatalf("issues = %v", issues)
	}
	if normalized.Kind != Kind || normalized.Version != Version || normalized.WorkflowRoot != "/pubdata/demo" {
		t.Fatalf("normalized = %#v", normalized)
	}
	if len(normalized.Tasks) != 2 || len(normalized.Tasks[0].Program.File) == 0 || normalized.Tasks[0].Outputs[1].Deliver != plan.DeliverLocal {
		t.Fatalf("tasks = %#v", normalized.Tasks)
	}
	qc := normalized.Tasks[1]
	if len(qc.Needs) != 1 || qc.Needs[0] != "prepare" || len(qc.Conditions) != 2 {
		t.Fatalf("qc dependencies = needs %#v conditions %#v", qc.Needs, qc.Conditions)
	}
	foundImplicit := false
	for _, condition := range qc.Conditions {
		if condition.Task == "prepare" && condition.On == plan.ConditionSucceeded && condition.Implicit {
			foundImplicit = true
		}
	}
	if !foundImplicit {
		t.Fatalf("inputs.from did not add an implicit success condition: %#v", qc.Conditions)
	}
	if manifest == nil || len(manifest.Storage) != 1 || manifest.Storage[0].Name != StorageName ||
		len(manifest.Raw) != 1 || manifest.Raw[0].Path != "raw/visits.csv" || manifest.Study.Protocol != "SYN-001" {
		t.Fatalf("manifest = %#v", manifest)
	}
	if doc.Study == nil || doc.Study.Protocol != "SYN-001" || len(doc.Acceptance.Required) != 1 {
		t.Fatalf("doc = %#v", doc)
	}
}

func TestParseRejectsOldFormatAndUnsafeReferences(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"compute-plan", "kind: compute-plan\nversion: 1\nname: old\ntasks: []\n", "unsupported workflow kind"},
		{"old-steps-shape", "version: 1\nname: old\nsteps:\n  - file: a.sas\n", "parse workflow"},
		{"version", "kind: sas-workflow\nversion: 2\nname: bad\nsteps: []\n", "unsupported workflow version"},
		{"dot-id", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /p\nsteps:\n  - id: a.b\n    program: a.sas\n", "no dots or separators"},
		{"unknown-dep", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /p\nsteps:\n  - id: a\n    program: a.sas\n    depends: [missing]\n", "unknown step"},
		{"unsupported-condition", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /p\nsteps:\n  - id: a\n    program: a.sas\n  - id: b\n    program: b.sas\n    depends: [a.Maybe]\n", "unsupported condition"},
		{"root-relative", "kind: sas-workflow\nversion: 1\nname: bad\nroot: relative\nsteps:\n  - id: a\n    program: a.sas\n", "absolute SAS-side path"},
		{"output-needs-root", "kind: sas-workflow\nversion: 1\nname: bad\nsteps:\n  - id: a\n    program: a.sas\n    outputs:\n      - name: x\n        path: out/x.csv\n", "requires root"},
		{"deliver-reference", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /p\nsteps:\n  - id: a\n    program: a.sas\n    outputs:\n      - name: x\n        path: out/x.csv\n        verify: reference\n        deliver: local\n", "deliver: local requires verify: bytes"},
		{"acceptance-unknown", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /p\nsteps:\n  - id: a\n    program: a.sas\nacceptance:\n  required: [a.missing]\n", "has no output"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, issues, err := Parse("workflow.yaml", []byte(tc.body))
			if err != nil {
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
				return
			}
			combined := []string{}
			for _, issue := range issues {
				combined = append(combined, issue.String())
			}
			if !plan.HasErrors(issues) || !strings.Contains(strings.Join(combined, "\n"), tc.want) {
				t.Fatalf("issues = %v, want %q", issues, tc.want)
			}
		})
	}
}

func TestParseLocalOnlyWorkflowNeedsNoManifest(t *testing.T) {
	normalized, manifest, _, issues, err := Parse("workflow.yaml", []byte(`kind: sas-workflow
version: 1
name: qc-drill
steps:
  - id: qc
    program: qc.sas
`))
	if err != nil || plan.HasErrors(issues) || manifest != nil {
		t.Fatalf("parse = manifest %v issues %v err %v", manifest, issues, err)
	}
	if len(normalized.Tasks) != 1 || normalized.Tasks[0].Program.File != "qc.sas" {
		t.Fatalf("plan = %#v", normalized)
	}
}
