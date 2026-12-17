package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newRootCommand(ioStreams cliIO) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "viya-cli",
		Short:         "Run SAS clinical programs and collect Viya evidence",
		SilenceUsage:  true,
		SilenceErrors: true,
		Long: `viya-cli runs SAS programs on SAS Viya for clinical statistical programming.

It supports Compute execution, single-file SAS workflows, project/NAS path
resolution, deployed Studio flow requests, Batch ODS delivery, and approved
Visual Analytics reports. Results separate execution, QC, evidence, and
deliverables.

Authentication comes from flags, environment variables, or a read-only official
sas-viya profile cache (~/.sas). Run "viya-cli auth status" to inspect the
selected profile, endpoint, context, and token expiry without changing anything.`,
	}
	cmd.SetOut(ioStreams.stdout)
	cmd.SetErr(ioStreams.stderr)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usageError{err: err}
	})
	cmd.Version = version
	cmd.SetVersionTemplate("viya-cli {{.Version}}\n")
	cmd.AddCommand(newVersionCommand(ioStreams))
	cmd.AddCommand(newRunCommand(ioStreams))
	cmd.AddCommand(newAuthCommand(ioStreams))
	cmd.AddCommand(newComputeCommand(ioStreams))
	cmd.AddCommand(newWorkflowCommand(ioStreams))
	cmd.AddCommand(newAPICommand(ioStreams))
	cmd.AddCommand(newCASCommand(ioStreams))
	cmd.AddCommand(newDataCommand(ioStreams))
	cmd.AddCommand(newFilesCommand(ioStreams))
	cmd.AddCommand(newJobsCommand(ioStreams))
	cmd.AddCommand(newBatchCommand(ioStreams))
	cmd.AddCommand(newSessionCommand(ioStreams))
	cmd.AddCommand(newVACommand(ioStreams))
	cmd.AddCommand(newStudioCommand(ioStreams))
	cmd.AddCommand(newProjectCommand(ioStreams))
	cmd.AddCommand(newRecoverCommand(ioStreams))
	cmd.AddCommand(newSkillsCommand(ioStreams))
	return cmd
}

func newRunCommand(ioStreams cliIO) *cobra.Command {
	opts := &runOptions{
		cfg: cliConfig{
			Timeout:       5 * time.Minute,
			PollInterval:  2 * time.Second,
			IncludeOutput: false,
		},
	}

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Execute SAS code in a Compute session and return diagnostics",
		Example: `  viya-cli run --code "data _null_; put 'hello'; run;"
  viya-cli run --file program.sas
  viya-cli run --file - < program.sas
  viya-cli run --file program.sas --artifact-dir ./artifacts/run-001
  viya-cli run --file program.sas --qc strict -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.cfg = configFromCommand(cmd, opts.cfg)
			return runSAS(cmd.Context(), ioStreams, opts)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.code, "code", "", "SAS code to execute")
	flags.StringVar(&opts.file, "file", "", "Path to a .sas file to execute, or - for stdin")
	flags.StringVar(&opts.artifactDir, "artifact-dir", "", "Create a new run directory and write program/log/listing/result/manifest evidence")
	flags.StringVar(&opts.projectFile, "project", "", "Project manifest used for SAS-side path bindings and client-to-Pod program path mapping")
	flags.StringArrayVar(&opts.mounts, "mount", nil, "Map a logical storage to a local path for program/input binding (repeatable)")
	flags.BoolVar(&opts.includeNotes, "include-notes", false, "Include NOTE lines in diagnostics")
	flags.BoolVar(&opts.failOnWarning, "fail-on-warning", false, "Deprecated alias for --qc warnings")
	flags.StringVar(&opts.qcPolicy, "qc", "", "QC gate: off, errors (default), warnings, or strict")
	flags.BoolVar(&opts.printLog, "print-log", false, "Print full log/listing in text output (JSON still follows --include-output)")
	addConfigFlags(flags, &opts.cfg)
	flags.Var(&trackedString{target: &opts.cfg.ContextID, set: &opts.cfg.ContextIDSet}, "context-id", "Compute context ID")
	flags.Var(&trackedString{target: &opts.cfg.ContextName, set: &opts.cfg.ContextNameSet}, "context-name", "Compute context name")
	flags.StringVar(&opts.cfg.SessionID, "session-id", "", "Reuse an existing Compute session ID; it is not deleted")
	flags.DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Compute job polling interval")
	flags.BoolVar(&opts.cfg.KeepSession, "keep-session", opts.cfg.KeepSession, "Keep the Compute session after execution")
	flags.BoolVar(&opts.cfg.IncludeOutput, "include-output", opts.cfg.IncludeOutput, "Include log and listing text in JSON output")

	return cmd
}

func newCASCommand(ioStreams cliIO) *cobra.Command {
	opts := &casOptions{
		cfg: cliConfig{
			Timeout: 5 * time.Minute,
		},
	}

	cmd := &cobra.Command{
		Use:   "cas",
		Short: "Discover CAS servers, libraries, tables, columns, and rows",
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)

	cmd.AddCommand(newCASServersCommand(ioStreams, opts))
	cmd.AddCommand(newCASLibsCommand(ioStreams, opts))
	cmd.AddCommand(newCASTablesCommand(ioStreams, opts))
	cmd.AddCommand(newCASTableInfoCommand(ioStreams, opts))
	cmd.AddCommand(newCASColumnsCommand(ioStreams, opts))
	cmd.AddCommand(newCASRowsCommand(ioStreams, opts))
	return cmd
}

func newCASServersCommand(ioStreams cliIO, opts *casOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "servers",
		Short: "List CAS servers",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCASCommand(ioStreams, opts, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetCASServers(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum servers to return")
	return cmd
}

func newCASLibsCommand(ioStreams cliIO, opts *casOptions) *cobra.Command {
	var server string
	var limit int
	cmd := &cobra.Command{
		Use:   "caslibs",
		Short: "List CAS libraries on a CAS server",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("server", server); err != nil {
				return writeCASFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runCASCommand(ioStreams, opts, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetCASLibs(ctx, server, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "CAS server name or ID")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum caslibs to return")
	return cmd
}

func newCASTablesCommand(ioStreams cliIO, opts *casOptions) *cobra.Command {
	var server string
	var caslib string
	var limit int
	cmd := &cobra.Command{
		Use:   "tables",
		Short: "List tables in a CAS library",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("server", server); err != nil {
				return writeCASFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("caslib", caslib); err != nil {
				return writeCASFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runCASCommand(ioStreams, opts, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetCASTables(ctx, server, caslib, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "CAS server name or ID")
	cmd.Flags().StringVar(&caslib, "caslib", "", "CAS library name")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum tables to return")
	return cmd
}

func newCASTableInfoCommand(ioStreams cliIO, opts *casOptions) *cobra.Command {
	var table casTableFlags
	cmd := &cobra.Command{
		Use:   "table-info",
		Short: "Get metadata for a CAS table",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := table.require(); err != nil {
				return writeCASFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runCASCommand(ioStreams, opts, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetCASTableInfo(ctx, table.server, table.caslib, table.table)
			})
		},
	}
	table.addFlags(cmd.Flags())
	return cmd
}

func newCASColumnsCommand(ioStreams cliIO, opts *casOptions) *cobra.Command {
	var table casTableFlags
	var limit int
	cmd := &cobra.Command{
		Use:   "columns",
		Short: "List columns for a CAS table",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := table.require(); err != nil {
				return writeCASFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runCASCommand(ioStreams, opts, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetCASTableColumns(ctx, table.server, table.caslib, table.table, viya.ListOptions{Limit: limit})
			})
		},
	}
	table.addFlags(cmd.Flags())
	cmd.Flags().IntVar(&limit, "limit", 200, "Maximum columns to return")
	return cmd
}

func newCASRowsCommand(ioStreams cliIO, opts *casOptions) *cobra.Command {
	var table casTableFlags
	var start int
	var limit int
	cmd := &cobra.Command{
		Use:   "rows",
		Short: "Fetch sample rows from a CAS table",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := table.require(); err != nil {
				return writeCASFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runCASCommand(ioStreams, opts, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetCASTableRows(ctx, table.server, table.caslib, table.table, viya.ListOptions{Start: start, Limit: limit})
			})
		},
	}
	table.addFlags(cmd.Flags())
	cmd.Flags().IntVar(&start, "start", 0, "Row offset")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum rows to return")
	return cmd
}

func newDataCommand(ioStreams cliIO) *cobra.Command {
	opts := &dataOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "data",
		Short: "Upload and promote CAS data",
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newDataUploadCSVCommand(ioStreams, opts))
	cmd.AddCommand(newDataPromoteCommand(ioStreams, opts))
	return cmd
}

func newDataUploadCSVCommand(ioStreams cliIO, opts *dataOptions) *cobra.Command {
	var table casTableFlags
	var file string
	cmd := &cobra.Command{
		Use:   "upload-csv",
		Short: "Upload CSV data into a CAS table",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := table.require(); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			content, err := readInputFile(file, ioStreams.stdin)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.UploadCSVToCASTable(ctx, table.server, table.caslib, table.table, content)
			})
		},
	}
	table.addFlags(cmd.Flags())
	cmd.Flags().StringVar(&file, "file", "", "Path to a CSV file to upload, or - for stdin")
	return cmd
}

func newDataPromoteCommand(ioStreams cliIO, opts *dataOptions) *cobra.Command {
	var table casTableFlags
	cmd := &cobra.Command{
		Use:   "promote",
		Short: "Promote a CAS table to global scope",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := table.require(); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.PromoteCASTable(ctx, table.server, table.caslib, table.table)
			})
		},
	}
	table.addFlags(cmd.Flags())
	return cmd
}

func newFilesCommand(ioStreams cliIO) *cobra.Command {
	opts := &filesOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "files",
		Short: "List, upload, and download Viya Files Service files",
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newFilesListCommand(ioStreams, opts))
	cmd.AddCommand(newFilesUploadCommand(ioStreams, opts))
	cmd.AddCommand(newFilesDownloadCommand(ioStreams, opts))
	return cmd
}

func newFilesListCommand(ioStreams cliIO, opts *filesOptions) *cobra.Command {
	var limit int
	var filterName string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Viya Files Service files",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetFiles(ctx, viya.FileListOptions{Limit: limit, FilterName: filterName})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum files to return")
	cmd.Flags().StringVar(&filterName, "filter-name", "", "Optional file name substring filter")
	return cmd
}

func newFilesUploadCommand(ioStreams cliIO, opts *filesOptions) *cobra.Command {
	var name string
	var file string
	var contentType string
	cmd := &cobra.Command{
		Use:   "upload",
		Short: "Upload a file to the Viya Files Service",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("name", name); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			content, err := readInputFile(file, ioStreams.stdin)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.UploadFile(ctx, name, contentType, content)
			})
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Name for the uploaded file")
	cmd.Flags().StringVar(&file, "file", "", "Path to a file to upload, or - for stdin")
	cmd.Flags().StringVar(&contentType, "content-type", "text/plain", "MIME type for the uploaded file")
	return cmd
}

func newFilesDownloadCommand(ioStreams cliIO, opts *filesOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "download",
		Short: "Download a Viya Files Service file",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.DownloadFile(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "File ID to download")
	return cmd
}

type jobSubmitResult struct {
	viya.JobExecutionJob
	Accepted      bool   `json:"accepted"`
	Status        string `json:"status"`
	SchemaVersion int    `json:"schemaVersion"`
}

func isTerminalJobExecutionState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "failed", "error", "canceled", "cancelled", "timedout", "timed_out":
		return true
	default:
		return false
	}
}

func classifyJobExecutionState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed":
		return statusSucceeded
	case "failed", "error":
		return statusFailed
	case "canceled", "cancelled":
		return statusCanceled
	case "timedout", "timed_out":
		return statusTimedOut
	default:
		return statusUnknown
	}
}

func newJobsCommand(ioStreams cliIO) *cobra.Command {
	opts := &jobsOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "job",
		Short: "Submit and inspect SAS Job Execution jobs",
		Long: `SAS Job Execution jobs.

Singular "job" matches the official sas-viya job command. A definition, a
request, a flow, and an actual run are different objects: this command submits
or executes a persisted request by explicit ID, then inspects the resulting run.
It does not edit definitions, deploy flows, or schedule runs. Use studio
export-code for a .flw export; use sas-viya for official Job Flow creation and
scheduling.`,
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newJobsSubmitCommand(ioStreams, opts))
	cmd.AddCommand(newJobsExecuteCommand(ioStreams, opts))
	cmd.AddCommand(newJobsRequestsCommand(ioStreams, opts))
	cmd.AddCommand(newJobsRequestCommand(ioStreams, opts))
	cmd.AddCommand(newJobsListCommand(ioStreams, opts))
	cmd.AddCommand(newJobsStatusCommand(ioStreams, opts))
	cmd.AddCommand(newJobsCancelCommand(ioStreams, opts))
	cmd.AddCommand(newJobsLogCommand(ioStreams, opts))
	return cmd
}

func newJobsSubmitCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var code string
	var file string
	var name string
	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Submit SAS code as a Job Execution job",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateCodeSource(code, file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			sasCode, err := readCode(code, file, ioStreams.stdin)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if strings.TrimSpace(sasCode) == "" {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, fmt.Errorf("SAS code is required; pass --code, --file, or stdin via --file -"))
			}
			return runViyaCommandWithConfig(cmd.Context(), ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client, cfg cliConfig) (any, error) {
				job, err := client.SubmitJobExecutionCode(ctx, viya.SubmitJobExecutionCodeRequest{
					Name:        name,
					Code:        sasCode,
					ContextName: cfg.ContextName,
				})
				if err != nil {
					return nil, err
				}
				status := statusAccepted
				if isTerminalJobExecutionState(job.State) {
					status = classifyJobExecutionState(job.State)
				}
				return jobSubmitResult{JobExecutionJob: job, Accepted: status == statusAccepted, Status: status, SchemaVersion: cliResultSchemaVersion}, nil
			})
		},
	}
	cmd.Flags().StringVar(&code, "code", "", "SAS code to submit")
	cmd.Flags().StringVar(&file, "file", "", "Path to a .sas file to submit, or - for stdin")
	cmd.Flags().StringVar(&name, "name", "", "Job name")
	cmd.Flags().StringVar(&opts.cfg.ContextName, "context-name", "", "Compute context name")
	return cmd
}

func newJobsListCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Job Execution jobs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetJobExecutionJobs(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum jobs to return")
	return cmd
}

func newJobsStatusCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Get Job Execution job status",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetJobExecutionJob(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Job ID")
	return cmd
}

func newJobsCancelCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel a Job Execution job by updating its state",
		Long: `Update a Job Execution job to canceled through the documented state operation.

A DELETE on the job removes the job record; it is not cancellation and is not
used here. Local cancellation of a waiting client does not prove the remote job
stopped.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if err := client.CancelJobExecutionJob(ctx, id); err != nil {
					return nil, err
				}
				return fmt.Sprintf("Job %s state update requested (canceled).", id), nil
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Job ID")
	return cmd
}

// validateJobExecutionLogContent conservatively rejects obvious non-log
// responses that the pinned SDK exposes only as available text (for example an
// HTTP 200 HTML login/error page). The SDK does not expose the media type on
// JobExecutionLogInfo, so ambiguous non-HTML content cannot be proven to be a
// SAS log by this check alone; that limitation is documented.
func validateJobExecutionLogContent(content string) error {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	head := lower
	if len(head) > 1024 {
		head = head[:1024]
	}
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") ||
		strings.HasPrefix(lower, "<head") || strings.HasPrefix(lower, "<body") ||
		(strings.Contains(head, "<html") && strings.Contains(head, "</html>")) {
		return fmt.Errorf("job log response is an HTML document, not SAS log text")
	}
	if strings.HasPrefix(trimmed, "{") {
		var payload map[string]any
		if json.Unmarshal([]byte(trimmed), &payload) == nil {
			for _, key := range []string{"httpStatusCode", "errorCode", "error", "message", "details"} {
				if _, exists := payload[key]; exists {
					return fmt.Errorf("job log response is a JSON error/message document, not SAS log text")
				}
			}
		}
	}
	return nil
}

type jobLogResult struct {
	OK        bool   `json:"ok"`
	JobID     string `json:"jobId"`
	State     string `json:"state,omitempty"`
	Available bool   `json:"available"`
	Location  string `json:"logLocation,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Log       string `json:"log,omitempty"`
	Error     string `json:"error,omitempty"`
}

func newJobsLogCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var id string
	var out string
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Retrieve a Job Execution job log",
		Long: `Retrieve the log through the job's logLocation member.

Permission failures, a log that the provider has not produced yet, and a log
that is no longer available are reported separately instead of being rendered
as an empty log. Raw text is written by default; --out writes the same content
to a file.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			client, ctx, cancel, cfg, err := newConfiguredClient(opts.cfg)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
			}
			defer cancel()
			info, err := getJobExecutionJobLog(ctx, client, id)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
			}
			if info.Available {
				if contentErr := validateJobExecutionLogContent(info.Content); contentErr != nil {
					info.Available = false
					info.Reason = contentErr.Error()
					info.Content = ""
				}
			}
			if out != "" {
				if !info.Available {
					return writeCommandFailure(ioStreams.stdout, cfg.Output, fmt.Errorf("job %s log is not available: %s", id, info.Reason))
				}
				if err := os.WriteFile(out, []byte(info.Content), 0o600); err != nil {
					return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
				}
			}
			result := jobLogResult{OK: info.Available, JobID: id, State: info.State, Available: info.Available, Location: info.Location, Reason: info.Reason, Log: info.Content}
			if cfg.Output == "json" {
				if err := writeCommandOutput(ioStreams.stdout, cfg.Output, result); err != nil {
					return err
				}
				if !info.Available {
					return exitError{code: 1}
				}
				return nil
			}
			if !info.Available {
				_, writeErr := fmt.Fprintf(ioStreams.stdout, "log unavailable: %s\n", info.Reason)
				if writeErr != nil {
					return writeErr
				}
				return exitError{code: 1}
			}
			if out == "" {
				_, writeErr := fmt.Fprint(ioStreams.stdout, info.Content)
				if writeErr == nil && !strings.HasSuffix(info.Content, "\n") {
					_, writeErr = fmt.Fprintln(ioStreams.stdout)
				}
				return writeErr
			}
			_, writeErr := fmt.Fprintf(ioStreams.stdout, "wrote job %s log to %s\n", id, out)
			return writeErr
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Job ID")
	cmd.Flags().StringVar(&out, "out", "", "Write the log to this file instead of printing it")
	return cmd
}

type jobExecutionActionResult struct {
	SchemaVersion          int             `json:"schemaVersion"`
	OK                     bool            `json:"ok"`
	Accepted               bool            `json:"accepted,omitempty"`
	SubmissionStatus       string          `json:"submissionStatus,omitempty"`
	RunID                  string          `json:"runId,omitempty"`
	RunRecord              string          `json:"runRecord,omitempty"`
	RequestID              string          `json:"requestId"`
	RequestName            string          `json:"requestName,omitempty"`
	RequestVersion         int             `json:"requestVersion,omitempty"`
	RequestModifiedTime    string          `json:"requestModifiedTime,omitempty"`
	RequestVersionSource   string          `json:"requestVersionSource,omitempty"`
	ObservedRequestVersion int             `json:"observedRequestVersion,omitempty"`
	JobID                  string          `json:"jobId,omitempty"`
	State                  string          `json:"state,omitempty"`
	Status                 string          `json:"status,omitempty"`
	Diagnostics            []sasDiagnostic `json:"diagnostics,omitempty"`
	QC                     qcSummary       `json:"qc"`
	Evidence               evidenceBundle  `json:"evidence"`
	ArtifactDir            string          `json:"artifactDir,omitempty"`
	ArtifactError          string          `json:"artifactError,omitempty"`
	ErrorCode              string          `json:"errorCode,omitempty"`
	Phase                  string          `json:"phase,omitempty"`
	Resume                 *resumeInfo     `json:"resume,omitempty"`
	Warnings               []string        `json:"warnings,omitempty"`
	Error                  string          `json:"error,omitempty"`
}

func newJobsExecuteCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var requestID string
	var wait bool
	var artifactDir string
	var qcPolicy string
	cmd := &cobra.Command{
		Use:   "execute",
		Short: "Run an already deployed Job Execution request (for example a Studio flow)",
		Long: `Submit the persisted job request identified by --request-id.

This is the deployed-job path: it uses the official createJobRequestJob
operation and does not submit inline code, replace the request, or redeploy a
Studio .flw. Editing a flow in Studio requires redeploying it before this
command can run the new version.`,
		Example: `  viya-cli job execute --request-id 8f14e45f -o json
  viya-cli job execute --request-id 8f14e45f --artifact-dir ./artifacts/flow-001`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			failureResult := func(code, phase string, err error) error {
				return writeJobActionResult(ioStreams, opts.cfg.Output, jobExecutionActionResult{
					SchemaVersion: cliResultSchemaVersion, RequestID: requestID,
					Error: err.Error(), ErrorCode: code, Phase: phase,
					SubmissionStatus: submissionNotSubmitted,
					QC:               qcSummary{Policy: qcPolicyErrors, Status: qcNotRun},
					Evidence:         evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
				})
			}
			if err := requireFlag("request-id", requestID); err != nil {
				return failureResult("usage.invalid_input", "usage", err)
			}
			policy, err := normalizeQCPolicy(qcPolicy, false)
			if err != nil {
				return failureResult("usage.invalid_qc_policy", "usage", err)
			}
			artifact, err := prepareArtifactDir(artifactDir)
			if err != nil {
				return writeJobActionResult(ioStreams, opts.cfg.Output, jobExecutionActionResult{
					SchemaVersion: cliResultSchemaVersion, RequestID: requestID,
					Error: err.Error(), ErrorCode: "artifact.preflight_failed", Phase: "artifacts",
					SubmissionStatus: submissionNotSubmitted,
					QC:               qcSummary{Policy: policy, Status: qcNotRun}, Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
				})
			}
			if artifact != nil {
				defer artifact.Close()
				artifactDir = artifact.Dir
			}
			runID := newRunID()
			recordDir := ""
			if artifact != nil {
				runID = artifact.RunID
				recordDir = artifact.Dir
			}
			recorder, recordErr := newRunRecorder(recordDir, "job-execute", runID)
			if recordErr != nil {
				return writeJobActionResult(ioStreams, opts.cfg.Output, jobExecutionActionResult{
					SchemaVersion: cliResultSchemaVersion, RunID: runID, RequestID: requestID,
					Error: recordErr.Error(), ErrorCode: "record.failed", Phase: "record",
					SubmissionStatus: submissionNotSubmitted,
					QC:               qcSummary{Policy: policy, Status: qcNotRun}, Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
				})
			}
			_ = recorder.Update(func(record *runRecord) {
				record.Backend = "job-execution"
				record.Phase = "read_request"
				record.QCPolicy = policy
				record.Source = runSource{Operation: "job-execute", RequestID: requestID}
				record.ArtifactDir = recordDir
			})
			client, ctx, cancel, cfg, err := newConfiguredClientContext(cmd.Context(), opts.cfg)
			if err != nil {
				_ = recorder.Update(func(record *runRecord) {
					record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
					record.Environment.Profile = cfg.Profile
					record.Phase = "auth"
					record.ErrorCode = "auth.failed"
					record.Error = err.Error()
				})
				return writeJobActionResult(ioStreams, cfg.Output, jobExecutionActionResult{
					SchemaVersion: cliResultSchemaVersion, RunID: runID, RunRecord: recorder.Path(), RequestID: requestID,
					Error: err.Error(), ErrorCode: "auth.failed", Phase: "auth",
					SubmissionStatus: submissionNotSubmitted,
					QC:               qcSummary{Policy: policy, Status: qcNotRun}, Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
				})
			}
			defer cancel()
			_ = recorder.Update(func(record *runRecord) {
				record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
				record.Environment.Profile = cfg.Profile
				record.Environment.Backend = "job-execution"
				record.Environment.ContextID = cfg.ContextID
				record.Environment.ContextName = cfg.ContextName
				record.Phase = "read_request"
			})
			result := jobExecutionActionResult{
				SchemaVersion:    cliResultSchemaVersion,
				RunID:            runID,
				RunRecord:        recorder.Path(),
				SubmissionStatus: submissionNotSubmitted,
				RequestID:        requestID,
				QC:               qcSummary{Policy: policy, Status: qcNotRun},
				Evidence:         evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
				ArtifactDir:      artifactDir,
			}

			request, err := client.GetJobExecutionRequest(ctx, requestID)
			if err != nil {
				result.Error = err.Error()
				result.ErrorCode = "request.unreadable"
				result.Phase = "read_request"
				_ = recorder.Update(func(record *runRecord) {
					record.Phase = result.Phase
					record.ErrorCode = result.ErrorCode
					record.Error = result.Error
				})
				return writeJobActionResult(ioStreams, cfg.Output, result)
			}
			result.RequestID = request.ID
			result.RequestName = request.Name
			result.RequestVersion = request.Version
			result.RequestModifiedTime = formatOptionalTime(request.ModifiedTimeStamp)
			if result.RequestID == "" {
				result.RequestID = requestID
			}
			if err := recorder.Update(func(record *runRecord) {
				record.Source.RequestID = result.RequestID
				record.Source.RequestVersion = request.Version
				record.IDs.RequestID = result.RequestID
				record.Environment.Backend = "job-execution"
				record.Status = submissionSubmitting
				record.Phase = "submit"
			}); err != nil {
				result.Error = err.Error()
				result.ErrorCode = "record.failed"
				result.Phase = "record"
				result.Status = statusUnknown
				result.SubmissionStatus = submissionNotSubmitted
				return writeJobActionResult(ioStreams, cfg.Output, result)
			}
			job, err := client.SubmitJobExecutionRequest(ctx, requestID)
			if err != nil {
				submitStatus := classifySubmitError(err)
				result.Error = err.Error()
				result.ErrorCode = "submit.failed"
				if submitStatus == submissionRejected {
					result.ErrorCode = "submit.rejected"
				}
				result.Phase = "submit"
				result.Status = statusUnknown
				result.SubmissionStatus = submitStatus
				_ = recorder.Update(func(record *runRecord) {
					record.Status = submitStatus
					record.Phase = "submit"
					record.ErrorCode = result.ErrorCode
					record.Error = result.Error
				})
				return writeJobActionResult(ioStreams, cfg.Output, result)
			}
			result.JobID = job.ID
			result.State = job.State
			result.Resume = &resumeInfo{JobRequestID: requestID, JobID: job.ID}
			if strings.TrimSpace(job.ID) == "" {
				result.OK = false
				result.Status = statusUnknown
				result.SubmissionStatus = submissionUnknown
				result.ErrorCode = "submit.missing_job_id"
				result.Phase = "submit"
				result.Error = "the Job Execution service accepted the request but did not return a job ID; no job can be queried and this is not a successful submission"
				_ = recorder.Update(func(record *runRecord) {
					record.Status = submissionUnknown
					record.Phase = "submit"
					record.ErrorCode = result.ErrorCode
					record.Error = result.Error
				})
				return writeJobActionResult(ioStreams, cfg.Output, result)
			}
			result.Accepted = true
			result.SubmissionStatus = submissionAccepted
			if err := recorder.Update(func(record *runRecord) {
				record.IDs.JobID = result.JobID
				record.IDs.RequestID = result.RequestID
				record.State = result.State
				record.Status = submissionAccepted
				record.Phase = "execute"
			}); err != nil {
				result.Error = err.Error()
				result.ErrorCode = "record.failed"
				result.Phase = "record"
				result.OK = false
				return writeJobActionResult(ioStreams, cfg.Output, result)
			}
			if artifact != nil {
				checkpoint := map[string]any{
					"kind":        "job-execution-request",
					"runId":       runID,
					"requestId":   requestID,
					"jobId":       job.ID,
					"state":       job.State,
					"submittedAt": time.Now().UTC().Format(time.RFC3339),
				}
				if checkpointErr := writeRunCheckpoint(artifact.Dir, "submitted-job", checkpoint); checkpointErr != nil {
					result.Error = "write submission checkpoint: " + checkpointErr.Error()
					result.ErrorCode = "record.failed"
					result.Phase = "record"
					result.OK = false
					_ = recorder.Update(func(record *runRecord) { record.ErrorCode = result.ErrorCode; record.Error = result.Error })
					return writeJobActionResult(ioStreams, cfg.Output, result)
				}
			}

			result.RequestVersionSource = "pre-submit-read"
			if job.JobRequest != nil && job.JobRequest.ID != "" {
				result.RequestVersionSource = "job-response"
				result.ObservedRequestVersion = job.JobRequest.Version
				if request.Version > 0 && job.JobRequest.Version > 0 && job.JobRequest.Version != request.Version {
					result.OK = false
					result.Status = statusUnknown
					result.ErrorCode = "request.version_mismatch"
					result.Phase = "submit"
					result.Error = fmt.Sprintf("submitted job reports request version %d, but the pre-submit snapshot was version %d; the running flow version cannot be verified", job.JobRequest.Version, request.Version)
					return writeJobActionResult(ioStreams, cfg.Output, result)
				}
			} else {
				result.Warnings = append(result.Warnings, "the job response has no jobRequest snapshot; request version metadata comes from the pre-submit read and the running version is unverified")
			}

			if !wait {
				if isTerminalJobExecutionState(result.State) {
					return finishJobExecution(ioStreams, client, cfg, artifact, recorder, request, &result, policy, "not-waited")
				}
				result.OK = true
				result.Status = statusAccepted
				result.QC = qcSummary{Policy: policy, Status: qcNotRun}
				result.Warnings = append(result.Warnings, "job was accepted but not waited; accepted is not a completed execution")
				return writeJobActionResultWithArtifacts(ioStreams, cfg.Output, artifact, request, &result, viya.JobExecutionLogInfo{})
			}

			finalJob, waitErr := client.WaitJobExecutionJob(ctx, job.ID, cfg.PollInterval)
			result.State = finalJob.State
			if waitErr != nil {
				result.OK = false
				result.Status = statusUnknown
				switch {
				case ctx.Err() == context.DeadlineExceeded:
					result.Status = statusTimedOut
				case ctx.Err() != nil:
					result.Status = statusCanceled
				}
				result.ErrorCode = "execute.wait_failed"
				result.Phase = "execute"
				result.Error = "wait did not complete: " + waitErr.Error()
				result.SubmissionStatus = submissionAccepted
				if isTerminalJobExecutionState(result.State) {
					result.SubmissionStatus = submissionRemoteTerminated
				}
				result.Warnings = append(result.Warnings, "local wait stopped; the remote Job Execution job may still be running. Re-query with `viya-cli recover --run-record "+recorder.Path()+"`; this CLI did not cancel the remote job")
				result.Evidence.Log = newEvidencePart(evidenceNotRequested)
				result.Evidence.Listing = newEvidencePart(evidenceNotRequested)
				_ = recorder.Update(func(record *runRecord) {
					record.State = result.State
					record.Status = result.SubmissionStatus
					record.Phase = result.Phase
					record.ErrorCode = result.ErrorCode
					record.Error = result.Error
				})
				return writeJobActionResultWithArtifacts(ioStreams, cfg.Output, artifact, request, &result, viya.JobExecutionLogInfo{})
			}
			return finishJobExecution(ioStreams, client, cfg, artifact, recorder, request, &result, policy, "waited")
		},
	}
	cmd.Flags().StringVar(&requestID, "request-id", "", "Persisted Job Execution request ID (not a job name)")
	cmd.Flags().BoolVar(&wait, "wait", true, "Wait for the job to reach a terminal state")
	cmd.Flags().StringVar(&artifactDir, "artifact-dir", "", "Create a new run directory for the request, job log, result, and manifest")
	cmd.Flags().StringVar(&qcPolicy, "qc", "", "QC gate: off, errors (default), warnings, or strict")
	cmd.Flags().DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Job polling interval")
	return cmd
}

// finishJobExecution reads the final job record and log, classifies execution
// and QC separately, and never turns an accepted or unknown state into success.
func finishJobExecution(ioStreams cliIO, client *viya.Client, cfg cliConfig, artifact *artifactSession, recorder *runRecorder, request viya.JobExecutionRequest, result *jobExecutionActionResult, policy string, waitMode string) error {
	readCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	info, infoErr := client.GetJobExecutionJob(readCtx, result.JobID)
	if infoErr == nil {
		result.State = info.State
		if info.Error != nil && info.Error.Message != "" {
			result.Warnings = append(result.Warnings, "job error: "+info.Error.Message)
		}
	} else {
		result.Warnings = append(result.Warnings, "get job: "+infoErr.Error())
	}
	logRecord, logErr := getJobExecutionJobLog(readCtx, client, result.JobID)
	logInfo := viya.JobExecutionLogInfo{
		JobID: logRecord.JobID, State: logRecord.State, Location: logRecord.Location,
		Available: logRecord.Available, Content: logRecord.Content, Reason: logRecord.Reason,
	}
	if logErr != nil {
		result.Warnings = append(result.Warnings, "get log: "+logErr.Error())
		result.Evidence.Log = newEvidencePart(evidenceMissing)
		result.Evidence.Log.Error = logErr.Error()
	} else if logRecord.Available {
		if contentErr := validateJobExecutionLogContent(logRecord.Content); contentErr != nil {
			result.Evidence.Log = newEvidencePart(evidenceMissing)
			result.Evidence.Log.Error = contentErr.Error()
			result.Warnings = append(result.Warnings, "job log rejected as non-log content: "+contentErr.Error())
			logRecord.Available = false
			logRecord.Reason = contentErr.Error()
			logRecord.Content = ""
			logInfo.Available = false
			logInfo.Reason = logRecord.Reason
			logInfo.Content = ""
		} else {
			status := evidenceComplete
			if strings.TrimSpace(logRecord.Content) == "" {
				status = evidenceEmpty
			}
			result.Evidence.Log = evidenceTextPart(logRecord.Content, status, "job-logLocation")
			if logRecord.UsedBounded {
				result.Evidence.Log.Source = "job-logLocation-bounded"
			}
		}
	} else {
		result.Evidence.Log = newEvidencePart(evidenceMissing)
		result.Evidence.Log.Error = logRecord.Reason
		result.Warnings = append(result.Warnings, "job log unavailable: "+logRecord.Reason)
	}
	result.Diagnostics = mergeDiagnostics(nil, parseSASDiagnostics(logRecord.Content, false), false)
	result.Status = classifyComputeStatus(result.State, result.Diagnostics, result.Evidence.Log)
	if infoErr == nil && info.Error != nil && info.Error.Message != "" && result.Status == statusSucceeded {
		result.Status = statusFailed
	}
	result.QC = evaluateQC(policy, result.Diagnostics, result.Evidence.Log)
	result.OK = statusOK(result.Status, result.QC)
	if !result.OK {
		result.ErrorCode = "execute.failed"
		result.Phase = "execute"
		result.Error = fmt.Sprintf("deployed job request %s finished with state %q (QC %s)", result.RequestID, result.State, result.QC.Status)
		if result.Evidence.Log.Status == evidenceMissing || result.Evidence.Log.Status == evidencePartial || result.Evidence.Log.Status == evidenceEmpty {
			result.ErrorCode = "evidence.incomplete"
			result.Phase = "evidence"
			result.Error = fmt.Sprintf("job %s log evidence is %s; success cannot be asserted", result.JobID, result.Evidence.Log.Status)
		}
	}
	if result.Status == statusAccepted || (waitMode == "waited" && !isTerminalJobExecutionState(result.State)) {
		result.OK = false
		result.Status = statusUnknown
		result.ErrorCode = "execute.wait_incomplete"
		result.Phase = "execute"
		result.Error = fmt.Sprintf("job %s did not reach a verified terminal state (last state %q)", result.JobID, result.State)
	}
	result.SubmissionStatus = submissionAccepted
	if isTerminalJobExecutionState(result.State) {
		result.SubmissionStatus = submissionRemoteTerminated
	}
	if recorder != nil {
		if err := recorder.Update(func(record *runRecord) {
			record.IDs.JobID = result.JobID
			record.IDs.RequestID = result.RequestID
			record.State = result.State
			record.Status = result.SubmissionStatus
			record.Phase = result.Phase
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
			record.Warnings = result.Warnings
			record.QCPolicy = policy
			record.LogSHA256 = result.Evidence.Log.SHA256
		}); err != nil {
			result.Warnings = append(result.Warnings, "run record could not be updated: "+err.Error())
			if result.ErrorCode == "" {
				result.ErrorCode = "record.failed"
				result.Phase = "record"
				result.Error = err.Error()
			}
			result.OK = false
		}
	}
	return writeJobActionResultWithArtifacts(ioStreams, cfg.Output, artifact, request, result, logInfo)
}

func writeJobActionResultWithArtifacts(ioStreams cliIO, output string, artifact *artifactSession, request viya.JobExecutionRequest, result *jobExecutionActionResult, logInfo viya.JobExecutionLogInfo) error {
	if artifact != nil {
		dir, artifactErr := writeJobExecutionArtifacts(artifact.Dir, request, *result, logInfo)
		if artifactErr != nil {
			result.ArtifactError = artifactErr.Error()
			result.OK = false
			if result.Error == "" {
				result.Error = artifactErr.Error()
				result.ErrorCode = "artifact.failed"
				result.Phase = "artifacts"
			} else {
				result.Warnings = append(result.Warnings, "artifact persistence failed: "+artifactErr.Error())
				result.Error += "; artifacts: " + artifactErr.Error()
			}
		} else {
			result.ArtifactDir = dir
		}
	}
	return writeJobActionResult(ioStreams, output, *result)
}

func newJobsRequestsCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "requests",
		Short: "List persisted Job Execution requests visible to the caller",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetJobExecutionRequests(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum requests to return")
	return cmd
}

func newJobsRequestCommand(ioStreams cliIO, opts *jobsOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "request",
		Short: "Get one persisted Job Execution request",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetJobExecutionRequest(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Persisted request ID")
	return cmd
}

func writeJobActionResult(ioStreams cliIO, output string, result jobExecutionActionResult) error {
	if result.SubmissionStatus == "" {
		result.SubmissionStatus = submissionNotSubmitted
	}
	if result.QC.Policy == "" {
		result.QC.Policy = qcPolicyErrors
		if result.QC.Status == "" {
			result.QC.Status = qcNotRun
		}
	}
	if result.Evidence.Log.Status == "" {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if err := writeJSON(ioStreams.stdout, result); err != nil {
			return err
		}
	} else {
		w := ioStreams.stdout
		if result.Error != "" {
			fmt.Fprintf(w, "error: %s\n", result.Error)
		}
		fmt.Fprintf(w, "request: %s", result.RequestID)
		if result.RequestVersion > 0 {
			fmt.Fprintf(w, " (version %d)", result.RequestVersion)
		}
		fmt.Fprintln(w)
		if result.RequestModifiedTime != "" {
			fmt.Fprintf(w, "request modified: %s\n", result.RequestModifiedTime)
		}
		if result.Status != "" {
			fmt.Fprintf(w, "status: %s\n", result.Status)
		}
		if result.QC.Status != "" {
			fmt.Fprintf(w, "qc: %s\n", result.QC.Status)
		}
		if result.JobID != "" {
			fmt.Fprintf(w, "job: %s\n", result.JobID)
		}
		if result.ArtifactDir != "" {
			fmt.Fprintf(w, "artifacts: %s\n", result.ArtifactDir)
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(w, "warning: %s\n", warning)
		}
	}
	if result.OK {
		return nil
	}
	return exitError{code: exitCodeFor(result.Phase)}
}

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func readInputFile(path string, stdin io.Reader) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(path)
}

func addConnectionFlags(flags *pflag.FlagSet, cfg *cliConfig) {
	flags.Var(&trackedString{target: &cfg.BaseURL, set: &cfg.BaseURLSet}, "base-url", "SAS Viya base URL")
	flags.Var(&trackedString{target: &cfg.ClientID}, "client-id", "OAuth client ID")
	flags.Var(&trackedString{target: &cfg.ClientSecret, set: &cfg.ClientSecretSet}, "client-secret", "OAuth client secret")
	flags.Var(&trackedString{target: &cfg.Username, set: &cfg.UsernameSet}, "username", "SAS username for the deployment-dependent password grant")
	flags.Var(&trackedString{target: &cfg.Password, set: &cfg.PasswordSet}, "password", "SAS password for the deployment-dependent password grant")
	flags.Var(&trackedString{target: &cfg.AccessToken, set: &cfg.AccessTokenSet}, "access-token", "Explicit bearer access token")
	flags.Var(&trackedString{target: &cfg.Profile, set: &cfg.ProfileSet}, "profile", "Official sas-viya profile name")
	flags.Var(&trackedString{target: &cfg.SASConfigDir, set: &cfg.SASConfigDirSet}, "sas-config-dir", "Directory containing the official config.json and credentials.json")
	flags.Var(&trackedString{target: &cfg.CAFile, set: &cfg.CAFileSet}, "ca-cert", "PEM CA bundle for an enterprise TLS endpoint (TLS verification stays enabled)")
	flags.BoolVar(&cfg.DisableOfficialCache, "no-official-cache", false, "Do not read the official sas-viya profile cache")
	flags.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "Maximum time to wait for SAS Viya API calls")
}

func addConfigFlags(flags *pflag.FlagSet, cfg *cliConfig) {
	addConnectionFlags(flags, cfg)
	flags.StringVarP(&cfg.Output, "output", "o", "text", "Output format: text or json")
}

type casTableFlags struct {
	server string
	caslib string
	table  string
}

func (f *casTableFlags) addFlags(flags *pflag.FlagSet) {
	flags.StringVar(&f.server, "server", "", "CAS server name or ID")
	flags.StringVar(&f.caslib, "caslib", "", "CAS library name")
	flags.StringVar(&f.table, "table", "", "CAS table name")
}

func (f casTableFlags) require() error {
	if err := requireFlag("server", f.server); err != nil {
		return err
	}
	if err := requireFlag("caslib", f.caslib); err != nil {
		return err
	}
	return requireFlag("table", f.table)
}

func newVACommand(ioStreams cliIO) *cobra.Command {
	opts := &reportsOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "va",
		Short: "SAS Visual Analytics reports",
		Long: `SAS Visual Analytics reports.

"dashboard" is a business description of a report presentation, not a separate
command or resource type. Resource identifiers stay reportId, and the REST
resource is a report. Visual Analytics output is not a substitute for a
validated ODS TFL deliverable.`,
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newReportsListCommand(ioStreams, opts))
	cmd.AddCommand(newReportsGetCommand(ioStreams, opts))
	newReportsVACommands(cmd, ioStreams, opts)
	return cmd
}

func newReportsListCommand(ioStreams cliIO, opts *reportsOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Visual Analytics reports",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.Reports.List(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum reports to return")
	return cmd
}

func newReportsGetCommand(ioStreams cliIO, opts *reportsOptions) *cobra.Command {
	var reportID string
	cmd := &cobra.Command{
		Use:   "get",
		Short: "Get report metadata and definition",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", reportID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.Reports.Get(ctx, reportID)
			})
		},
	}
	cmd.Flags().StringVar(&reportID, "id", "", "Report ID")
	return cmd
}
