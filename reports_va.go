package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const reportSpecVersion = 1

// reportSpec is a deliberately small declarative description of a Visual
// Analytics dashboard. It is not a complete report format and cannot express
// arbitrary SAS report definitions.
type reportSpec struct {
	Version            int                `json:"version" yaml:"version"`
	TemplateReportID   string             `json:"templateReportId,omitempty" yaml:"templateReportId,omitempty"`
	TargetFolder       string             `json:"targetFolder,omitempty" yaml:"targetFolder,omitempty"`
	Name               string             `json:"name" yaml:"name"`
	DataSource         *reportDataSource  `json:"dataSource,omitempty" yaml:"dataSource,omitempty"`
	OriginalDataSource *reportDataSource  `json:"originalDataSource,omitempty" yaml:"originalDataSource,omitempty"`
	Parameters         map[string]string  `json:"parameters,omitempty" yaml:"parameters,omitempty"`
	Pages              []reportPageSpec   `json:"pages,omitempty" yaml:"pages,omitempty"`
	Objects            []reportObjectSpec `json:"objects,omitempty" yaml:"objects,omitempty"`
}

type reportDataSource struct {
	Server  string `json:"server" yaml:"server"`
	Library string `json:"library" yaml:"library"`
	Table   string `json:"table" yaml:"table"`
}

type reportPageSpec struct {
	Name     string `json:"name" yaml:"name"`
	Position string `json:"position,omitempty" yaml:"position,omitempty"`
}

type reportObjectSpec struct {
	Type       string         `json:"type" yaml:"type"`
	Name       string         `json:"name,omitempty" yaml:"name,omitempty"`
	Label      string         `json:"label,omitempty" yaml:"label,omitempty"`
	Page       string         `json:"page,omitempty" yaml:"page,omitempty"`
	DataSource string         `json:"dataSource,omitempty" yaml:"dataSource,omitempty"`
	DataRoles  map[string]any `json:"dataRoles,omitempty" yaml:"dataRoles,omitempty"`
}

type reportPlanResult struct {
	SchemaVersion      int                `json:"schemaVersion"`
	OK                 bool               `json:"ok"`
	Mode               string             `json:"mode,omitempty"`
	PlanKind           string             `json:"planKind,omitempty"`
	Checked            bool               `json:"checked"`
	CheckStatus        string             `json:"checkStatus,omitempty"`
	TemplateReportID   string             `json:"templateReportId,omitempty"`
	TargetFolder       string             `json:"targetFolder,omitempty"`
	Name               string             `json:"name,omitempty"`
	DataSource         *reportDataSource  `json:"dataSource,omitempty"`
	OriginalDataSource *reportDataSource  `json:"originalDataSource,omitempty"`
	Parameters         map[string]string  `json:"parameters,omitempty"`
	Pages              []reportPageSpec   `json:"pages,omitempty"`
	Objects            []reportObjectSpec `json:"objects,omitempty"`
	Operations         []string           `json:"operations,omitempty"`
	Writes             []string           `json:"writes,omitempty"`
	Capability         []string           `json:"capabilityBoundaries,omitempty"`
	Observed           []reportDataSource `json:"observedDataSources,omitempty"`
	Problems           []string           `json:"problems,omitempty"`
	Error              string             `json:"error,omitempty"`
}

type reportCreateResult struct {
	SchemaVersion       int                `json:"schemaVersion"`
	OK                  bool               `json:"ok"`
	ReportID            string             `json:"reportId,omitempty"`
	ReportName          string             `json:"reportName,omitempty"`
	TargetFolder        string             `json:"targetFolder,omitempty"`
	TemplateReportID    string             `json:"templateReportId,omitempty"`
	DataSource          *reportDataSource  `json:"dataSource,omitempty"`
	OriginalDataSource  *reportDataSource  `json:"originalDataSource,omitempty"`
	Parameters          map[string]string  `json:"parameters,omitempty"`
	CreationStatus      string             `json:"creationStatus"`
	BindingStatus       string             `json:"bindingStatus"`
	Verified            bool               `json:"verified"`
	Verification        string             `json:"verification"`
	ObservedReportID    string             `json:"observedReportId,omitempty"`
	ObservedReportName  string             `json:"observedReportName,omitempty"`
	ObservedFolder      string             `json:"observedFolder,omitempty"`
	ObservedDataSources []reportDataSource `json:"observedDataSources,omitempty"`
	ObservedParameters  map[string]string  `json:"observedParameters,omitempty"`
	PreviewStatus       string             `json:"previewStatus"`
	Partial             bool               `json:"partial,omitempty"`
	Recovery            string             `json:"recovery,omitempty"`
	ArtifactDir         string             `json:"artifactDir,omitempty"`
	ErrorCode           string             `json:"errorCode,omitempty"`
	Phase               string             `json:"phase,omitempty"`
	Warnings            []string           `json:"warnings,omitempty"`
	Error               string             `json:"error,omitempty"`
}

type reportPreviewResult struct {
	SchemaVersion int         `json:"schemaVersion"`
	OK            bool        `json:"ok"`
	ReportID      string      `json:"reportId"`
	Format        string      `json:"format"`
	Object        string      `json:"object,omitempty"`
	OutPath       string      `json:"outPath,omitempty"`
	Bytes         int         `json:"bytes,omitempty"`
	SHA256        string      `json:"sha256,omitempty"`
	ContentType   string      `json:"contentType,omitempty"`
	Status        string      `json:"status"`
	JobLocation   string      `json:"jobLocation,omitempty"`
	JobID         string      `json:"jobId,omitempty"`
	Resume        *resumeInfo `json:"resume,omitempty"`
	ErrorCode     string      `json:"errorCode,omitempty"`
	Error         string      `json:"error,omitempty"`
}

func newReportsVACommands(cmd *cobra.Command, ioStreams cliIO, opts *reportsOptions) {
	cmd.AddCommand(newReportsPlanCommand(ioStreams, opts))
	cmd.AddCommand(newReportsCreateCommand(ioStreams, opts))
	cmd.AddCommand(newReportsPreviewCommand(ioStreams, opts))
}

func newReportsPlanCommand(ioStreams cliIO, opts *reportsOptions) *cobra.Command {
	var file string
	var check bool
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Parse and validate a Visual Analytics report spec; optionally run a read-only remote preflight",
		Long: `Parse the local report spec and print the planned operations. By default
this command is an offline syntax/schema plan and makes no HTTP requests.

With --check, it also performs a bounded read-only preflight: the template must
be readable, its content must expose the declared original data source, the
target folder must exist, and the replacement CAS table must be visible. It
never creates or updates a report.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			spec, err := loadReportSpec(file)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, usageError{err: err})
			}
			plan := planReport(spec)
			checkExitCode := 0
			if plan.OK && check {
				if err := preflightReportPlan(cmd.Context(), opts.cfg, &plan, spec); err != nil {
					plan.OK = false
					plan.Checked = true
					plan.CheckStatus = "failed"
					plan.Error = err.Error()
					checkExitCode = exitCodeForError(err)
				}
			}
			output, err := normalizeOutput(opts.cfg.Output)
			if err != nil {
				return err
			}
			if output == "json" {
				if err := writeJSON(ioStreams.stdout, plan); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(ioStreams.stdout, "mode: %s\nname: %s\ntarget: %s\n", plan.Mode, plan.Name, plan.TargetFolder)
				for _, operation := range plan.Operations {
					fmt.Fprintf(ioStreams.stdout, "  - %s\n", operation)
				}
				if plan.Checked {
					fmt.Fprintf(ioStreams.stdout, "remote check: %s\n", plan.CheckStatus)
				}
				if plan.Error != "" {
					fmt.Fprintf(ioStreams.stdout, "error: %s\n", plan.Error)
				}
			}
			if !plan.OK {
				if checkExitCode == 3 {
					return exitError{code: 3}
				}
				return exitError{code: 2}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Visual Analytics report spec in JSON or YAML")
	cmd.Flags().BoolVar(&check, "check", false, "Run a bounded read-only remote preflight (template, folder, original binding, CAS table)")
	return cmd
}

func newReportsCreateCommand(ioStreams cliIO, opts *reportsOptions) *cobra.Command {
	var file string
	var artifactDir string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a Visual Analytics report from an approved template or a limited from-scratch spec",
		Long: `Create a new Visual Analytics report.

Template mode derives the approved report with resultNameConflict=abort. When a
data source replacement is requested, the spec must also declare
originalDataSource; the CLI applies changeData and setParameterValue in the same
report-operation request, so the target folder never exposes a copy that still
points at the template source. The new report is then read back and verified from
structured metadata and content. The command does not claim a report is
"verified usable" when the actual data source, parameters, folder, report ID, or
preview cannot be confirmed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			spec, err := loadReportSpec(file)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, usageError{err: err})
			}
			plan := planReport(spec)
			if !plan.OK {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, usageErrorf("%s", plan.Error))
			}
			var artifact *artifactSession
			artifact, err = prepareArtifactDir(artifactDir)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if artifact != nil {
				defer artifact.Close()
			}
			client, ctx, cancel, cfg, err := newConfiguredClientContext(cmd.Context(), opts.cfg)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
			}
			defer cancel()
			result := createReportFromSpec(ctx, client, spec, artifact)
			if artifact != nil {
				result.ArtifactDir = artifact.Dir
				if err := writeReportArtifacts(artifact.Dir, spec, plan, result); err != nil {
					result.ArtifactDir = ""
					result.OK = false
					result.ErrorCode = "artifact.failed"
					result.Phase = "artifacts"
					if result.Error == "" {
						result.Error = err.Error()
					} else {
						result.Error += "; artifacts: " + err.Error()
					}
				}
			}
			if cfg.Output == "json" {
				if err := writeJSON(ioStreams.stdout, result); err != nil {
					return err
				}
			} else {
				if result.Error != "" {
					fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
				}
				fmt.Fprintf(ioStreams.stdout, "report: %s\n", result.ReportID)
				fmt.Fprintf(ioStreams.stdout, "name: %s\n", result.ReportName)
				fmt.Fprintf(ioStreams.stdout, "creation: %s\n", result.CreationStatus)
				fmt.Fprintf(ioStreams.stdout, "verification: %s (%s)\n", result.BindingStatus, result.Verification)
				fmt.Fprintf(ioStreams.stdout, "preview: %s\n", result.PreviewStatus)
				if result.Partial && result.Recovery != "" {
					fmt.Fprintf(ioStreams.stdout, "recovery: %s\n", result.Recovery)
				}
				if result.ArtifactDir != "" {
					fmt.Fprintf(ioStreams.stdout, "artifacts: %s\n", result.ArtifactDir)
				}
			}
			if !result.OK {
				return exitError{code: exitCodeFor(result.Phase)}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Visual Analytics report spec in JSON or YAML")
	cmd.Flags().StringVar(&artifactDir, "artifact-dir", "", "Optional new run directory for the plan, result, and manifest")
	return cmd
}

func newReportsPreviewCommand(ioStreams cliIO, opts *reportsOptions) *cobra.Command {
	var reportID string
	var format string
	var out string
	var object string
	var size string
	var force bool
	var filter string
	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Render a Visual Analytics report or report object to PNG or PDF",
		Long: `Render a Visual Analytics report to PNG or PDF.

A requested object is passed as reportObject. If the deployment cannot render
that scope, the command fails; it never silently falls back to the whole report.
Filters are not supported by this command and are rejected rather than ignored.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			result := reportPreviewResult{SchemaVersion: cliResultSchemaVersion, ReportID: reportID, Format: format, Object: object, OutPath: out, ContentType: ""}
			fail := func(code string, err error) error {
				result.ErrorCode = code
				result.Error = err.Error()
				result.Status = "failed"
				return writeReportPreviewResult(ioStreams, opts.cfg.Output, result)
			}
			if err := requireFlag("id", reportID); err != nil {
				return fail("usage.missing_id", err)
			}
			if format != "png" && format != "pdf" {
				return fail("usage.invalid_format", fmt.Errorf("--format must be png or pdf"))
			}
			if strings.TrimSpace(out) == "" {
				return fail("usage.missing_output", fmt.Errorf("--out is required"))
			}
			if filter != "" {
				return fail("unsupported.filter", fmt.Errorf("report filters are not supported by this command; refusing to export the unfiltered report as if the filter were applied"))
			}
			if !force {
				if info, statErr := os.Stat(out); statErr == nil {
					if info.IsDir() {
						return fail("usage.invalid_output", fmt.Errorf("%s is a directory; pass a file path", out))
					}
					return fail("output.exists", fmt.Errorf("%s already exists; pass --force to overwrite it", out))
				} else if !os.IsNotExist(statErr) {
					return fail("output.write_failed", statErr)
				}
			}
			client, ctx, cancel, cfg, err := newConfiguredClientContext(cmd.Context(), opts.cfg)
			if err != nil {
				return fail("auth.failed", err)
			}
			defer cancel()
			var content []byte
			var contentType string
			if format == "png" {
				content, contentType, err = client.ExportVAReportPNG(ctx, reportID, viya.VAReportImageOptions{ReportObject: object, Size: size, WaitSeconds: 30})
			} else {
				content, err = client.ExportVAReportPDF(ctx, reportID, viya.VAReportPDFOptions{ReportObjects: object, WaitSeconds: 30})
				contentType = "application/pdf"
			}
			if err != nil {
				var pending *viya.VAReportExportPendingError
				if errors.As(err, &pending) {
					result.OK = false
					result.Status = "pending"
					result.JobLocation = pending.Location
					result.JobID = pending.JobID
					result.Resume = &resumeInfo{JobID: pending.JobID, ExportJobURL: pending.Location}
					result.ErrorCode = "preview.pending"
					result.Error = "the export is asynchronous; no image was downloaded and the report is not verified. Poll the returned job location on the target Viya version or rerun preview after it finishes"
					return writeReportPreviewResult(ioStreams, cfg.Output, result)
				}
				return fail("preview.failed", err)
			}
			if len(content) == 0 {
				return fail("preview.empty", fmt.Errorf("export returned no bytes"))
			}
			if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
				return fail("output.write_failed", err)
			}
			if force {
				err = writeFileAtomic(out, content, 0o600)
			} else {
				err = writeFileExclusive(out, content, 0o600)
			}
			if err != nil {
				return fail("output.write_failed", err)
			}
			result.OK = true
			result.Status = "rendered"
			result.Bytes = len(content)
			result.SHA256 = sha256HexBytes(content)
			result.ContentType = contentType
			return writeReportPreviewResult(ioStreams, cfg.Output, result)
		},
	}
	cmd.Flags().StringVar(&reportID, "id", "", "Report ID")
	cmd.Flags().StringVar(&format, "format", "png", "Export format: png or pdf")
	cmd.Flags().StringVar(&out, "out", "", "Output file path")
	cmd.Flags().StringVar(&object, "object", "", "Optional report object or page label to export")
	cmd.Flags().StringVar(&size, "size", "1200px,900px", "PNG image size, for example 1200px,900px")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing output file")
	cmd.Flags().StringVar(&filter, "filter", "", "Unsupported: report filters are rejected")
	return cmd
}

func loadReportSpec(path string) (reportSpec, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return reportSpec{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	var spec reportSpec
	if err := decoder.Decode(&spec); err != nil {
		return reportSpec{}, fmt.Errorf("decode report spec %q: %w", path, err)
	}
	if spec.Version != reportSpecVersion {
		return reportSpec{}, fmt.Errorf("unsupported report spec version %d; only version %d is supported", spec.Version, reportSpecVersion)
	}
	if strings.TrimSpace(spec.Name) == "" {
		return reportSpec{}, fmt.Errorf("report spec name is required")
	}
	if spec.TargetFolder == "" {
		spec.TargetFolder = "/folders/folders/@myFolder"
	}
	return spec, nil
}

func planReport(spec reportSpec) reportPlanResult {
	result := reportPlanResult{
		SchemaVersion:      cliResultSchemaVersion,
		OK:                 true,
		PlanKind:           "offline",
		CheckStatus:        "not_checked",
		TemplateReportID:   spec.TemplateReportID,
		TargetFolder:       spec.TargetFolder,
		Name:               spec.Name,
		DataSource:         spec.DataSource,
		OriginalDataSource: spec.OriginalDataSource,
		Parameters:         spec.Parameters,
		Pages:              spec.Pages,
		Objects:            spec.Objects,
		Writes:             []string{},
	}
	var problems []string
	if spec.TemplateReportID != "" {
		result.Mode = "template-copy"
		if spec.DataSource != nil {
			if spec.OriginalDataSource == nil {
				problems = append(problems, "template mode with dataSource requires originalDataSource so the CLI can use changeData from the template source to the replacement source")
			} else if sameDataSource(*spec.OriginalDataSource, *spec.DataSource) {
				problems = append(problems, "originalDataSource and dataSource are identical; there is no replacement to verify")
			} else {
				result.Operations = append(result.Operations,
					"changeData from "+spec.OriginalDataSource.Server+" / "+spec.OriginalDataSource.Library+"."+spec.OriginalDataSource.Table+
						" to "+spec.DataSource.Server+" / "+spec.DataSource.Library+"."+spec.DataSource.Table,
				)
			}
		}
		for _, name := range sortedKeys(spec.Parameters) {
			result.Operations = append(result.Operations, "setParameterValue "+name)
		}
		if len(result.Operations) == 0 {
			result.Operations = append(result.Operations, "copy report "+spec.TemplateReportID, "resultNameConflict=abort")
		} else {
			result.Operations = append(result.Operations, "derive report "+spec.TemplateReportID+" with all operations in one request", "resultNameConflict=abort")
		}
		if len(spec.Pages) > 0 || len(spec.Objects) > 0 {
			problems = append(problems, "template mode ignores pages/objects; remove them or use from-scratch mode instead of silently dropping requested structure")
		}
		result.Writes = append(result.Writes, "create a new report derived from "+spec.TemplateReportID+" in "+spec.TargetFolder)
	} else {
		result.Mode = "from-scratch"
		if spec.OriginalDataSource != nil {
			problems = append(problems, "originalDataSource is only valid in template mode")
		}
		if spec.DataSource == nil {
			problems = append(problems, "from-scratch mode requires dataSource")
		}
		if len(spec.Objects) == 0 {
			problems = append(problems, "from-scratch mode requires at least one supported object")
		}
		result.Operations = append(result.Operations, "create report", "resultNameConflict=abort")
		if spec.DataSource != nil {
			result.Operations = append(result.Operations, "addData "+spec.DataSource.Server+" / "+spec.DataSource.Library+"."+spec.DataSource.Table)
		}
		for _, page := range spec.Pages {
			result.Operations = append(result.Operations, "addPage "+page.Name)
		}
		for _, object := range spec.Objects {
			if !supportedReportObject(object.Type) {
				problems = append(problems, fmt.Sprintf("object type %q is outside the verified capability boundary (supported: barChart, pieChart, listTable)", object.Type))
				continue
			}
			result.Operations = append(result.Operations, "addObject "+object.Type)
		}
		result.Writes = append(result.Writes, "create a new report in "+spec.TargetFolder)
	}
	for label, ds := range map[string]*reportDataSource{"dataSource": spec.DataSource, "originalDataSource": spec.OriginalDataSource} {
		if ds == nil {
			continue
		}
		if ds.Server == "" || ds.Library == "" || ds.Table == "" {
			problems = append(problems, label+" requires server, library, and table")
		}
	}
	if len(problems) > 0 {
		result.OK = false
		result.Problems = problems
		result.Error = strings.Join(problems, "; ")
	}
	result.Capability = []string{
		"template derivation with changeData in a single report operation request",
		"from-scratch barChart, pieChart, and listTable objects only",
		"structured binding verification from report content",
		"PDF/PNG preview without filters; asynchronous export is reported as pending",
	}
	return result
}

func supportedReportObject(kind string) bool {
	switch kind {
	case "barChart", "pieChart", "listTable":
		return true
	default:
		return false
	}
}

func createReportFromSpec(ctx context.Context, client *viya.Client, spec reportSpec, artifact *artifactSession) reportCreateResult {
	result := reportCreateResult{
		SchemaVersion:      cliResultSchemaVersion,
		ReportName:         spec.Name,
		TargetFolder:       spec.TargetFolder,
		TemplateReportID:   spec.TemplateReportID,
		DataSource:         spec.DataSource,
		OriginalDataSource: spec.OriginalDataSource,
		Parameters:         spec.Parameters,
		CreationStatus:     "not_created",
		BindingStatus:      "unverified",
		PreviewStatus:      "not_requested",
		Verification:       "unverified",
	}
	operations := reportOpsFromSpec(spec)
	var created viya.VAReportOperationsResponse
	var err error
	if spec.TemplateReportID != "" && len(operations) > 0 {
		// Derive the new report and apply every binding operation in one
		// request, so the target folder never exposes a copy that still points
		// at the template source. The template ETag prevents a concurrent
		// template change from being derived unnoticed.
		_, etag, metaErr := client.GetVAReportMetadata(ctx, spec.TemplateReportID)
		if metaErr != nil {
			result.Error = "read template metadata before derivation: " + metaErr.Error()
			result.ErrorCode = "report.create_failed"
			result.Phase = "create"
			result.CreationStatus = "failed"
			return result
		}
		created, err = client.CreateVAReportFromTemplate(ctx, spec.TemplateReportID, viya.VAReportOperationsRequest{
			Version:            1,
			ResultFolder:       spec.TargetFolder,
			ResultReportName:   spec.Name,
			ResultNameConflict: "abort",
			Operations:         operations,
		}, etag)
	} else if spec.TemplateReportID != "" {
		created, err = client.CopyVAReport(ctx, spec.TemplateReportID, viya.VAReportCopyRequest{
			ResultFolder:       spec.TargetFolder,
			ResultReportName:   spec.Name,
			ResultNameConflict: "abort",
		})
	} else {
		created, err = client.CreateVAReport(ctx, viya.VAReportOperationsRequest{
			Version:            1,
			ResultFolder:       spec.TargetFolder,
			ResultReportName:   spec.Name,
			ResultNameConflict: "abort",
			Operations:         operations,
		})
	}
	if err != nil {
		result.Error = readableReportError(err)
		result.ErrorCode = "report.create_failed"
		result.Phase = "create"
		result.CreationStatus = "failed"
		return result
	}
	result.ReportID = created.ResultReportID
	if result.ReportID == "" {
		result.ReportID = created.ID
	}
	if result.ReportID == "" {
		result.Error = "report service did not return a result report ID; refusing to claim a report was created"
		result.ErrorCode = "report.create_failed"
		result.Phase = "create"
		result.CreationStatus = "unknown"
		return result
	}
	result.CreationStatus = "created"

	observed, verificationErr := verifyReportBinding(ctx, client, result.ReportID, spec, created.Operations)
	result.ObservedReportID = observed.ReportID
	result.ObservedReportName = observed.ReportName
	result.ObservedFolder = observed.Folder
	result.ObservedDataSources = observed.DataSources
	result.ObservedParameters = observed.Parameters
	result.BindingStatus = observed.Status
	result.Verification = observed.Detail
	if verificationErr != nil {
		result.Error = verificationErr.Error()
		result.ErrorCode = "report.verification_failed"
		result.Phase = "verify"
		result.Partial = true
		result.Recovery = fmt.Sprintf("report %s exists but its binding is unverified. Read it with `viya-cli va get --id %s`; delete it only after review, then rerun with a corrected spec. This CLI did not retry or overwrite it.", result.ReportID, result.ReportID)
		return result
	}
	result.Verified = true
	result.OK = true
	return result
}

// reportVerification is the observed state read back from the service. The
// requested and observed values are kept separate so a report is never marked
// verified from a name or title match.
type reportVerification struct {
	ReportID    string
	ReportName  string
	Folder      string
	DataSources []reportDataSource
	Parameters  map[string]string
	Status      string
	Detail      string
}

func verifyReportBinding(ctx context.Context, client *viya.Client, reportID string, spec reportSpec, operationResults []map[string]any) (reportVerification, error) {
	verification := reportVerification{Status: "unverified"}
	metadata, _, err := client.GetVAReportMetadata(ctx, reportID)
	if err != nil {
		return verification, fmt.Errorf("read back new report metadata %s: %w", reportID, err)
	}
	verification.ReportID = mapString(metadata, "id")
	verification.ReportName = mapString(metadata, "name")
	verification.Folder = firstNonEmpty(mapString(metadata, "parentFolderUri"), mapString(metadata, "folderUri"), mapString(metadata, "folder"))
	if verification.ReportID == "" {
		return verification, fmt.Errorf("report metadata does not expose its ID; requested report %q is unverified", reportID)
	}
	if verification.ReportID != reportID {
		return verification, fmt.Errorf("report metadata returned id %q for requested report %q; refusing to verify a different object", verification.ReportID, reportID)
	}
	if verification.ReportName == "" {
		return verification, fmt.Errorf("report metadata does not expose a report name; the requested name %q is unverified", spec.Name)
	}
	if spec.Name != "" && verification.ReportName != spec.Name {
		return verification, fmt.Errorf("report metadata name is %q, not the requested %q", verification.ReportName, spec.Name)
	}
	if verification.Folder == "" {
		return verification, fmt.Errorf("report metadata does not expose its parent folder; target folder %q is unverified", spec.TargetFolder)
	}
	if !sameFolder(verification.Folder, spec.TargetFolder) {
		return verification, fmt.Errorf("report is in folder %q, not the requested %q", verification.Folder, spec.TargetFolder)
	}

	content, err := client.GetVAReportContent(ctx, reportID)
	if err != nil {
		return verification, fmt.Errorf("read back new report content %s: %w", reportID, err)
	}
	if len(content) == 0 {
		return verification, fmt.Errorf("new report %s returned empty content; binding cannot be verified", reportID)
	}
	if contentID := mapString(content, "id"); contentID != "" && contentID != reportID {
		return verification, fmt.Errorf("report content returned id %q for requested report %q", contentID, reportID)
	}
	dataSources, structured := reportContentDataSources(content)
	if !structured {
		verification.Status = "unsupported"
		return verification, fmt.Errorf("report content does not expose a structured dataSources collection; binding cannot be verified without falling back to text search")
	}
	verification.DataSources = dataSources

	if spec.DataSource != nil {
		if !containsDataSource(dataSources, *spec.DataSource) {
			verification.Status = "mismatch"
			return verification, fmt.Errorf("new report %s does not bind the requested data source %s/%s.%s; observed %s", reportID, spec.DataSource.Server, spec.DataSource.Library, spec.DataSource.Table, describeDataSources(dataSources))
		}
		for _, observed := range dataSources {
			if spec.OriginalDataSource != nil && sameDataSource(observed, *spec.OriginalDataSource) {
				verification.Status = "mismatch"
				return verification, fmt.Errorf("new report %s still contains the template source %s/%s.%s", reportID, spec.OriginalDataSource.Server, spec.OriginalDataSource.Library, spec.OriginalDataSource.Table)
			}
		}
		if len(dataSources) != 1 {
			verification.Status = "mismatch"
			return verification, fmt.Errorf("new report %s exposes %d data sources (%s); expected only the requested replacement source", reportID, len(dataSources), describeDataSources(dataSources))
		}
	}

	parameters := reportContentParameters(content)
	operationParameters := reportOperationParameterValues(operationResults)
	verification.Parameters = parameters
	for name, want := range spec.Parameters {
		got, ok := parameters[name]
		if !ok {
			verification.Status = "unverified"
			return verification, fmt.Errorf("new report %s does not expose requested parameter %q in persisted content; the write response alone is not sufficient", reportID, name)
		}
		if operationValue, operationKnown := operationParameters[name]; operationKnown && operationValue != got {
			verification.Status = "mismatch"
			return verification, fmt.Errorf("parameter %q write receipt is %q but persisted content reads %q", name, operationValue, got)
		}
		if got != want {
			verification.Status = "mismatch"
			return verification, fmt.Errorf("parameter %q is %q, not the requested %q", name, got, want)
		}
	}
	if spec.DataSource == nil && len(spec.Parameters) == 0 {
		verification.Status = "verified"
		verification.Detail = "read back report metadata and content; no data source or parameter change was requested"
		return verification, nil
	}
	verification.Status = "verified"
	verification.Detail = "read back report metadata, structured data sources, and parameter values; requested and observed bindings match"
	return verification, nil
}

func reportOpsFromSpec(spec reportSpec) []map[string]any {
	var operations []map[string]any
	if spec.DataSource != nil {
		replacement := reportDataSourceMap(*spec.DataSource)
		if spec.TemplateReportID != "" {
			if spec.OriginalDataSource == nil {
				return nil
			}
			operations = append(operations, map[string]any{"changeData": map[string]any{
				"originalData":    map[string]any{"cas": reportDataSourceMap(*spec.OriginalDataSource)},
				"replacementData": map[string]any{"cas": replacement},
			}})
		} else {
			operations = append(operations, map[string]any{"addData": map[string]any{"cas": replacement}})
		}
	}
	if spec.TemplateReportID == "" {
		for _, page := range spec.Pages {
			operations = append(operations, map[string]any{"addPage": map[string]any{"pageName": page.Name, "pagePosition": page.Position}})
		}
		for _, object := range spec.Objects {
			objectBody := map[string]any{
				"dataSource": defaultStringValue(object.DataSource, tableName(spec.DataSource)),
			}
			if len(object.DataRoles) > 0 {
				objectBody["dataRoles"] = object.DataRoles
			}
			op := map[string]any{
				"addObject": map[string]any{
					"object": map[string]any{object.Type: objectBody},
					"placement": map[string]any{
						"page": map[string]any{"target": defaultStringValue(object.Page, "Page 1"), "position": "start"},
					},
				},
			}
			operations = append(operations, op)
		}
	}
	for _, name := range sortedKeys(spec.Parameters) {
		operations = append(operations, map[string]any{"setParameterValue": map[string]any{"name": name, "value": spec.Parameters[name]}})
	}
	return operations
}

func reportDataSourceMap(ds reportDataSource) map[string]any {
	return map[string]any{"server": ds.Server, "library": ds.Library, "table": ds.Table}
}

// reportContentDataSources extracts CAS data sources from the documented report
// content document. It never searches free text. The boolean reports whether a
// structured dataSources collection was present at all.
func reportContentDataSources(content map[string]any) ([]reportDataSource, bool) {
	raw, ok := content["dataSources"]
	if !ok {
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	sources := make([]reportDataSource, 0, len(items))
	for _, item := range items {
		sourceMap, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		source, ok := dataSourceFromMap(sourceMap)
		if !ok {
			return nil, false
		}
		sources = append(sources, source)
	}
	return sources, true
}

func dataSourceFromMap(values map[string]any) (reportDataSource, bool) {
	for _, key := range []string{"casResource", "cas", "data", "source"} {
		if nested, ok := values[key].(map[string]any); ok {
			if source, ok := dataSourceFromMap(nested); ok {
				return source, true
			}
		}
	}
	source := reportDataSource{
		Server:  mapString(values, "server"),
		Library: mapString(values, "library"),
		Table:   mapString(values, "table"),
	}
	if source.Server == "" || source.Library == "" || source.Table == "" {
		return reportDataSource{}, false
	}
	return source, true
}

func reportContentParameters(content map[string]any) map[string]string {
	result := map[string]string{}
	if raw, ok := content["parameters"]; ok {
		collectParameterValues(raw, result)
	}
	if view, ok := content["view"].(map[string]any); ok {
		if raw, ok := view["parameters"]; ok {
			collectParameterValues(raw, result)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func collectParameterValues(raw any, result map[string]string) {
	switch typed := raw.(type) {
	case []any:
		for _, item := range typed {
			if values, ok := item.(map[string]any); ok {
				name := mapString(values, "name")
				if name == "" {
					continue
				}
				if value, ok := parameterValue(values); ok {
					result[name] = value
				}
			}
		}
	case map[string]any:
		for name, value := range typed {
			result[name] = fmt.Sprint(value)
		}
	}
}

func parameterValue(values map[string]any) (string, bool) {
	for _, key := range []string{"value", "values", "defaultValue"} {
		value, ok := values[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case string:
			return typed, true
		case []any:
			if len(typed) == 1 {
				return fmt.Sprint(typed[0]), true
			}
			parts := make([]string, 0, len(typed))
			for _, item := range typed {
				parts = append(parts, fmt.Sprint(item))
			}
			return strings.Join(parts, ","), true
		default:
			return fmt.Sprint(typed), true
		}
	}
	return "", false
}

func reportOperationParameterValues(results []map[string]any) map[string]string {
	values := map[string]string{}
	for _, result := range results {
		raw, ok := result["setParameterValue"].(map[string]any)
		if !ok {
			continue
		}
		name := mapString(raw, "name")
		if name == "" {
			continue
		}
		if value, ok := parameterValue(raw); ok {
			values[name] = value
		}
	}
	return values
}

func sameDataSource(a, b reportDataSource) bool {
	return strings.EqualFold(strings.TrimSpace(a.Server), strings.TrimSpace(b.Server)) &&
		strings.EqualFold(strings.TrimSpace(a.Library), strings.TrimSpace(b.Library)) &&
		strings.EqualFold(strings.TrimSpace(a.Table), strings.TrimSpace(b.Table))
}

func containsDataSource(sources []reportDataSource, want reportDataSource) bool {
	for _, source := range sources {
		if sameDataSource(source, want) {
			return true
		}
	}
	return false
}

func describeDataSources(sources []reportDataSource) string {
	if len(sources) == 0 {
		return "(none)"
	}
	parts := make([]string, 0, len(sources))
	for _, source := range sources {
		parts = append(parts, source.Server+"/"+source.Library+"."+source.Table)
	}
	return strings.Join(parts, ", ")
}

func sameFolder(a, b string) bool {
	normalize := func(value string) string {
		value = strings.TrimSpace(value)
		value = strings.TrimPrefix(value, "folders/folders/")
		value = strings.TrimPrefix(value, "/folders/folders/")
		return strings.Trim(value, "/")
	}
	return strings.EqualFold(normalize(a), normalize(b))
}

func mapString(values map[string]any, key string) string {
	value, ok := values[key]
	if !ok {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// preflightReportPlan performs only read operations: template metadata/content,
// target folder, and replacement CAS table visibility.
func preflightReportPlan(parent context.Context, cfg cliConfig, plan *reportPlanResult, spec reportSpec) error {
	client, ctx, cancel, _, err := newConfiguredClientContext(parent, cfg)
	if err != nil {
		return err
	}
	defer cancel()
	plan.Checked = true
	plan.PlanKind = "offline+remote-preflight"
	var problems []string
	if spec.TemplateReportID != "" {
		metadata, _, err := client.GetVAReportMetadata(ctx, spec.TemplateReportID)
		if err != nil {
			return fmt.Errorf("template %s is not readable: %w", spec.TemplateReportID, err)
		}
		if name := mapString(metadata, "name"); name == "" {
			problems = append(problems, "template metadata does not expose a name")
		}
		content, err := client.GetVAReportContent(ctx, spec.TemplateReportID)
		if err != nil {
			return fmt.Errorf("template content %s is not readable: %w", spec.TemplateReportID, err)
		}
		sources, structured := reportContentDataSources(content)
		plan.Observed = sources
		if spec.DataSource != nil && spec.OriginalDataSource != nil {
			if !structured {
				return fmt.Errorf("template content does not expose structured dataSources; original source cannot be checked")
			}
			if !containsDataSource(sources, *spec.OriginalDataSource) {
				return fmt.Errorf("template content does not contain the declared original data source %s/%s.%s; observed %s", spec.OriginalDataSource.Server, spec.OriginalDataSource.Library, spec.OriginalDataSource.Table, describeDataSources(sources))
			}
		}
	}
	folderID := strings.TrimPrefix(strings.TrimPrefix(spec.TargetFolder, "/folders/folders/"), "folders/folders/")
	if folderID == "" {
		problems = append(problems, "targetFolder does not identify a folder")
	} else if _, err := client.GetFolder(ctx, folderID); err != nil {
		return fmt.Errorf("target folder %s is not readable: %w", spec.TargetFolder, err)
	}
	if spec.DataSource != nil {
		if _, err := client.GetCASTableInfo(ctx, spec.DataSource.Server, spec.DataSource.Library, spec.DataSource.Table); err != nil {
			return fmt.Errorf("replacement CAS table %s/%s.%s is not readable: %w", spec.DataSource.Server, spec.DataSource.Library, spec.DataSource.Table, err)
		}
	}
	if len(problems) > 0 {
		plan.CheckStatus = "incomplete"
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	plan.CheckStatus = "verified_read_only"
	return nil
}

func readableReportError(err error) string {
	var apiErr *viya.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 409:
			return "a report with the target name already exists in the destination folder; choose a new name (this command never overwrites)"
		case 403:
			return "permission denied while creating or binding the report"
		}
	}
	return err.Error()
}

func tableName(ds *reportDataSource) string {
	if ds == nil {
		return ""
	}
	return ds.Table
}

func defaultStringValue(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func writeReportPreviewResult(ioStreams cliIO, output string, result reportPreviewResult) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if err := writeJSON(ioStreams.stdout, result); err != nil {
			return err
		}
	} else if result.OK {
		fmt.Fprintf(ioStreams.stdout, "rendered report %s %s to %s (%d bytes)\n", result.ReportID, result.Format, result.OutPath, result.Bytes)
	} else if result.Status == "pending" {
		fmt.Fprintf(ioStreams.stdout, "preview pending: job %s at %s\n", result.JobID, result.JobLocation)
		fmt.Fprintln(ioStreams.stdout, "no image was downloaded; the report is not verified")
	} else {
		fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
	}
	if result.OK {
		return nil
	}
	return exitError{code: 1}
}

func writeReportArtifacts(dir string, spec reportSpec, plan reportPlanResult, result reportCreateResult) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	specJSON, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	planJSON, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "spec.json"), specJSON, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "plan.json"), planJSON, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return err
	}
	manifest := map[string]any{
		"schemaVersion":       cliResultSchemaVersion,
		"kind":                "visual-analytics-report",
		"runId":               newRunID(),
		"reportId":            result.ReportID,
		"reportName":          result.ReportName,
		"templateId":          result.TemplateReportID,
		"creationStatus":      result.CreationStatus,
		"bindingStatus":       result.BindingStatus,
		"verified":            result.Verified,
		"verification":        result.Verification,
		"observedReportId":    result.ObservedReportID,
		"observedFolder":      result.ObservedFolder,
		"observedDataSources": result.ObservedDataSources,
		"observedParameters":  result.ObservedParameters,
		"partial":             result.Partial,
		"recovery":            result.Recovery,
		"previewStatus":       result.PreviewStatus,
		"specSha256":          sha256HexBytes(specJSON),
		"resultSha256":        sha256HexBytes(resultJSON),
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600)
}
