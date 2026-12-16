package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
	"github.com/spf13/cobra"
)

// newWorkflowCommand exposes the single-file SAS workflow. Its help stays
// intentionally short: purpose, inputs, commands, and minimal examples only.
func newWorkflowCommand(ioStreams cliIO) *cobra.Command {
	opts := &computeOptions{cfg: cliConfig{}}
	cmd := &cobra.Command{
		Use:   "workflow",
		Short: "Check and run a single-file SAS workflow",
		Long: `Run a reviewed set of SAS programs and collect delivery evidence from one file.

A workflow is one YAML or JSON file (kind: sas-workflow, version: 1) that
optionally declares study metadata, input snapshots, a SAS-side root, steps,
named outputs, local delivery, and acceptance conditions. It does not scan
folders for SAS files and does not require a separate project or plan file.

workflow check is offline and read-only. workflow run repeats the same
preflight before any remote change and runs every listed step, or the selected
target and its required upstream steps.`,
		Example: `  viya-cli workflow check --file workflow.yaml
  viya-cli workflow run --file workflow.yaml --mount root=/mnt/sas/project
  viya-cli workflow run --file workflow.yaml --target qc --artifact-dir ./artifacts/qc-001`,
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.PersistentFlags().Var(&trackedString{target: &opts.cfg.ContextID, set: &opts.cfg.ContextIDSet}, "context-id", "Compute context ID")
	cmd.PersistentFlags().Var(&trackedString{target: &opts.cfg.ContextName, set: &opts.cfg.ContextNameSet}, "context-name", "Compute context name")
	cmd.PersistentFlags().DurationVar(&opts.cfg.PollInterval, "poll-interval", 2*time.Second, "Compute job polling interval")
	cmd.PersistentFlags().BoolVar(&opts.cfg.KeepSession, "keep-session", false, "Keep Compute sessions created by the workflow")
	cmd.PersistentFlags().BoolVar(&opts.cfg.IncludeOutput, "include-output", false, "Include log and listing text in JSON output")
	cmd.AddCommand(newWorkflowCheckCommand(ioStreams, opts))
	cmd.AddCommand(newWorkflowRunCommand(ioStreams, opts))
	return cmd
}

type workflowFlags struct {
	file        string
	mounts      []string
	maxParallel int
	qc          string
	target      string
	artifactDir string
}

func (f *workflowFlags) addCommon(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.file, "file", "", "Path to a workflow file in YAML or JSON")
	cmd.Flags().StringArrayVar(&f.mounts, "mount", nil, "Map the workflow SAS root (root=/local/path) or another storage for local verification (repeatable)")
	cmd.Flags().IntVar(&f.maxParallel, "max-parallel", 0, "Maximum isolated steps to run at once (overrides maxParallel)")
	cmd.Flags().StringVar(&f.qc, "qc", "", "QC gate override: off, errors, warnings, or strict")
	cmd.Flags().StringVar(&f.target, "target", "", "Run only this step and its required upstream steps")
}

func newWorkflowCheckCommand(ioStreams cliIO, opts *computeOptions) *cobra.Command {
	flags := &workflowFlags{}
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Validate a workflow offline and show steps, dependencies, outputs, and conditions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			failCheck := func(code, phase string, err error) error {
				result := planCheckResult{
					SchemaVersion: cliResultSchemaVersion, Kind: plan.Kind, Version: plan.Version,
					File: flags.file, OK: false,
					Graph:    plan.Graph{Order: []string{}, Levels: [][]string{}, Edges: []plan.Edge{}},
					Sessions: []planSessionSummary{}, Tasks: []planTaskSummary{},
					Error: err.Error(), ErrorCode: code, Phase: phase,
				}
				normalized, normErr := normalizeOutput(opts.cfg.Output)
				if normErr != nil {
					return normErr
				}
				if normalized == "json" {
					if writeErr := writeJSON(ioStreams.stdout, result); writeErr != nil {
						return writeErr
					}
				} else if _, writeErr := fmt.Fprintf(ioStreams.stdout, "error: %s\n", err.Error()); writeErr != nil {
					return writeErr
				}
				return exitError{code: 2}
			}
			if err := requireFlag("file", flags.file); err != nil {
				return failCheck("usage.invalid_input", "usage", err)
			}
			mounts, err := parseStorageMounts(flags.mounts)
			if err != nil {
				return failCheck("usage.invalid_input", "usage", err)
			}
			if flags.maxParallel < 0 {
				return failCheck("usage.invalid_input", "usage", usageErrorf("--max-parallel must be at least 1"))
			}
			if flags.qc != "" {
				if err := validateQCValue(flags.qc); err != nil {
					return failCheck("usage.invalid_qc_policy", "usage", err)
				}
			}
			result, _, _, _, err := checkPlan(planCheckOptions{
				file: flags.file, mounts: mounts, qc: flags.qc,
				maxParallel: flags.maxParallel, target: flags.target,
			})
			if err != nil {
				return failCheck("usage.invalid_workflow", "usage", err)
			}
			normalized, err := normalizeOutput(opts.cfg.Output)
			if err != nil {
				return err
			}
			if normalized == "json" {
				if err := writeJSON(ioStreams.stdout, result); err != nil {
					return err
				}
			} else if err := writePlanCheckText(ioStreams.stdout, result); err != nil {
				return err
			}
			if !result.OK {
				return exitError{code: 2}
			}
			return nil
		},
	}
	flags.addCommon(cmd)
	return cmd
}

func newWorkflowRunCommand(ioStreams cliIO, opts *computeOptions) *cobra.Command {
	flags := &workflowFlags{}
	runOpts := &planRunOptions{}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a workflow and collect verified delivery evidence",
		Long: `Run the steps explicitly listed in one workflow file.

The preflight is identical to workflow check. A failed preflight submits no
job. Steps run in dependency order; a failed step blocks steps whose success
condition is unmet while explicit diagnostic branches (for example
depends: [prepare.Failed]) and independent branches continue. The original
failure is never erased by a successful diagnostic step. A local timeout or
interrupt stops new dispatch, keeps already submitted IDs, and never resubmits.

By default artifacts are written to a new directory under artifacts/ so two
runs cannot share stale evidence. Use --artifact-dir to choose a new directory.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			failRun := func(code, phase string, err error) error {
				result := planRunResult{
					SchemaVersion: cliResultSchemaVersion, Kind: plan.Kind, File: flags.file,
					OK: false, Tasks: []planTaskResult{},
					QC:               qcSummary{Policy: qcPolicyErrors, Status: qcNotRun},
					Deliverables:     newDeliverableBundle(),
					SubmissionStatus: submissionNotSubmitted,
					Error:            err.Error(), ErrorCode: code, Phase: phase,
				}
				return writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, result, 2)
			}
			if err := requireFlag("file", flags.file); err != nil {
				return failRun("usage.invalid_input", "usage", err)
			}
			mounts, err := parseStorageMounts(flags.mounts)
			if err != nil {
				return failRun("usage.invalid_input", "usage", err)
			}
			if flags.maxParallel < 0 {
				return failRun("usage.invalid_input", "usage", usageErrorf("--max-parallel must be at least 1"))
			}
			if flags.qc != "" {
				if err := validateQCValue(flags.qc); err != nil {
					return failRun("usage.invalid_qc_policy", "usage", err)
				}
			}
			runOpts.cfg = configFromCommand(cmd, opts.cfg)
			runOpts.cfg.Output = opts.cfg.Output
			runOpts.file = flags.file
			runOpts.mounts = mounts
			runOpts.maxParallel = flags.maxParallel
			runOpts.qc = flags.qc
			runOpts.target = flags.target
			runOpts.artifactDir = flags.artifactDir
			runOpts.keepSession = runOpts.cfg.KeepSession
			runOpts.includeOutput = runOpts.cfg.IncludeOutput
			_, err = runPlan(cmd.Context(), ioStreams, *runOpts)
			return err
		},
	}
	flags.addCommon(cmd)
	cmd.Flags().StringVar(&flags.artifactDir, "artifact-dir", "", "New directory for the workflow, result, manifest, and per-step evidence")
	return cmd
}

func validateQCValue(value string) error {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "off", "errors", "warnings", "strict":
		return nil
	default:
		return fmt.Errorf("unsupported --qc policy %q; use off, errors, warnings, or strict", value)
	}
}

// parseStorageMounts combines repeatable flags, the comma-separated
// VIYA_CLI_STORAGE_MOUNTS value, and per-storage VIYA_CLI_MOUNT_<NAME>
// environment variables. Mounts are machine configuration; they are never
// written to the project manifest.
func parseStorageMounts(flagValues []string) ([]project.Mount, error) {
	values := append([]string(nil), flagValues...)
	if raw := strings.TrimSpace(os.Getenv("VIYA_CLI_STORAGE_MOUNTS")); raw != "" {
		values = append(values, strings.Split(raw, ",")...)
	}
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, "VIYA_CLI_MOUNT_") {
			continue
		}
		storage := strings.ToLower(strings.TrimPrefix(name, "VIYA_CLI_MOUNT_"))
		values = append(values, storage+"="+value)
	}
	var mounts []project.Mount
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		storage, root, ok := strings.Cut(value, "=")
		if !ok {
			return nil, fmt.Errorf("invalid --mount %q; use storage=/absolute/local/path", value)
		}
		storage = strings.TrimSpace(storage)
		root = strings.TrimSpace(root)
		if storage == "" || root == "" {
			return nil, fmt.Errorf("invalid --mount %q; storage and local path are required", value)
		}
		mounts = append(mounts, project.Mount{Storage: storage, LocalRoot: root})
	}
	return mounts, nil
}
