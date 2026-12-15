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

// newComputePlanCommand exposes the versioned compute-plan DAG. `check` is
// always offline; `run` reuses the same preflight before any remote change.
func newComputePlanCommand(ioStreams cliIO, opts *computeOptions) *cobra.Command {
	planCmd := &cobra.Command{
		Use:   "plan",
		Short: "Check and run a versioned Compute DAG plan",
		Long: `Check and run a compute-plan document.

A plan is a versioned YAML or JSON DAG (kind: compute-plan, version: 1).
Dependencies come only from each task's needs. Tasks are isolated Compute
sessions by default; tasks with the same explicit session run one at a time in
that shared session because WORK tables and macro state are not concurrent.

compute plan check is offline: it reads local files, resolves project paths, and
prints the graph, sessions, programs, outputs, and capability limits. It makes
no Viya request and writes no file. compute plan run repeats that preflight and
refuses to submit anything when it fails.`,
	}
	planCmd.PersistentFlags().Var(&trackedString{target: &opts.cfg.ContextID, set: &opts.cfg.ContextIDSet}, "context-id", "Compute context ID")
	planCmd.PersistentFlags().Var(&trackedString{target: &opts.cfg.ContextName, set: &opts.cfg.ContextNameSet}, "context-name", "Compute context name")
	planCmd.PersistentFlags().DurationVar(&opts.cfg.PollInterval, "poll-interval", 2*time.Second, "Compute job polling interval")
	planCmd.PersistentFlags().BoolVar(&opts.cfg.KeepSession, "keep-session", false, "Keep Compute sessions created by the plan")
	planCmd.PersistentFlags().BoolVar(&opts.cfg.IncludeOutput, "include-output", false, "Include log and listing text in JSON output")

	planCmd.AddCommand(newComputePlanCheckCommand(ioStreams, opts))
	planCmd.AddCommand(newComputePlanRunCommand(ioStreams, opts))
	return planCmd
}

type planFlags struct {
	file        string
	project     string
	mounts      []string
	maxParallel int
	qc          string
	artifactDir string
}

func (f *planFlags) addCommon(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.file, "file", "", "Path to a compute-plan file in YAML or JSON")
	cmd.Flags().StringVar(&f.project, "project", "", "Path to a project manifest (defaults to the plan's project field)")
	cmd.Flags().StringArrayVar(&f.mounts, "mount", nil, "Map a logical storage to a local path, for example shared=/mnt/sas/project/cmxxx/xxxxx (repeatable)")
	cmd.Flags().IntVar(&f.maxParallel, "max-parallel", 0, "Maximum isolated tasks to run at once (overrides maxParallel)")
	cmd.Flags().StringVar(&f.qc, "qc", "", "QC gate override: off, errors, warnings, or strict")
}

func (f *planFlags) resolveFile(args []string) string {
	if f.file == "" && len(args) > 0 {
		f.file = args[0]
	}
	return f.file
}

func (f *planFlags) mountsForRun() ([]project.Mount, error) {
	return parseStorageMounts(f.mounts)
}

func newComputePlanCheckCommand(ioStreams cliIO, opts *computeOptions) *cobra.Command {
	flags := &planFlags{}
	cmd := &cobra.Command{
		Use:   "check [plan.yaml]",
		Short: "Validate a plan and print its DAG, sessions, paths, and limits",
		Args:  cobra.MaximumNArgs(1),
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
			file := flags.resolveFile(args)
			if err := requireFlag("file", file); err != nil {
				return failCheck("usage.invalid_input", "usage", err)
			}
			mounts, err := flags.mountsForRun()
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
				file:        file,
				project:     flags.project,
				mounts:      mounts,
				qc:          flags.qc,
				maxParallel: flags.maxParallel,
			})
			if err != nil {
				return failCheck("usage.invalid_plan", "usage", err)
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

func newComputePlanRunCommand(ioStreams cliIO, opts *computeOptions) *cobra.Command {
	flags := &planFlags{}
	runOpts := &planRunOptions{}
	cmd := &cobra.Command{
		Use:   "run [plan.yaml]",
		Short: "Run a compute-plan DAG and collect verified evidence",
		Args:  cobra.MaximumNArgs(1),
		Long: `Run a compute-plan DAG.

The preflight is identical to compute plan check. A failed preflight submits no
job. Tasks run in dependency order; a failed task blocks every dependent task
while independent branches continue. A local timeout or interrupt stops
dispatch, keeps already submitted job IDs, and keeps sessions because it does
not prove the remote jobs stopped. This command never resubmits automatically.

By default artifacts are written to a new directory under artifacts/ so two
runs cannot share stale evidence. Use --artifact-dir to choose a new directory.`,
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
			file := flags.resolveFile(args)
			if err := requireFlag("file", file); err != nil {
				return failRun("usage.invalid_input", "usage", err)
			}
			mounts, err := flags.mountsForRun()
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
			runOpts.file = file
			runOpts.projectFile = flags.project
			runOpts.mounts = mounts
			runOpts.maxParallel = flags.maxParallel
			runOpts.qc = flags.qc
			runOpts.artifactDir = flags.artifactDir
			runOpts.keepSession = runOpts.cfg.KeepSession
			runOpts.includeOutput = runOpts.cfg.IncludeOutput
			_, err = runPlan(cmd.Context(), ioStreams, *runOpts)
			return err
		},
	}
	flags.addCommon(cmd)
	cmd.Flags().StringVar(&flags.artifactDir, "artifact-dir", "", "New directory for the plan, result, manifest, and per-task evidence")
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
