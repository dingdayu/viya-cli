package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
)

type studioExportResult struct {
	SchemaVersion       int    `json:"schemaVersion"`
	OK                  bool   `json:"ok"`
	Source              string `json:"source,omitempty"`
	Reference           string `json:"reference,omitempty"`
	MediaType           string `json:"mediaType,omitempty"`
	ContextID           string `json:"contextId,omitempty"`
	SessionID           string `json:"sessionId,omitempty"`
	SessionMayBeCreated bool   `json:"sessionMayBeCreated"`
	OutPath             string `json:"outPath,omitempty"`
	Bytes               int    `json:"bytes,omitempty"`
	SHA256              string `json:"sha256,omitempty"`
	InitCode            bool   `json:"initCode"`
	WrapperCode         bool   `json:"wrapperCode"`
	UserAutoExec        bool   `json:"userAutoExec"`
	Executed            bool   `json:"executed"`
	ErrorCode           string `json:"errorCode,omitempty"`
	Error               string `json:"error,omitempty"`
}

func newStudioCommand(ioStreams cliIO) *cobra.Command {
	opts := &studioOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "studio",
		Short: "Read Studio flow metadata and export generated SAS code",
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newStudioExportCodeCommand(ioStreams, opts))
	return cmd
}

type studioOptions struct {
	cfg cliConfig
}

func newStudioExportCodeCommand(ioStreams cliIO, opts *studioOptions) *cobra.Command {
	var source string
	var path string
	var mediaType string
	var outPath string
	var initCode bool
	var wrapperCode bool
	var noAutoExec bool
	var force bool
	var contextID string
	var sessionID string
	cmd := &cobra.Command{
		Use:   "export-code",
		Short: "Export the SAS code Studio would run for a flow, without executing it",
		Long: `Ask Studio Development for the code generated from a SAS Content or Compute item.

This command writes the generated SAS to --out and never executes, deploys, or
modifies the source flow. A Compute reference may cause the deployment to create
a short-lived reading session; pass --session-id to reuse a session or inspect
the returned sessionMayBeCreated flag. Generated code is useful for review and
debugging; re-running it with another context, session, or external dependency
may not be equivalent to the original flow.`,
		Example: `  viya-cli studio export-code --source content --path "/Users/me/flow.flw" --media-type application/vnd.sas.dataflow --out ./generated.sas
  viya-cli studio export-code --source compute --path "/home/me/program.sas" --media-type application/vnd.sas.program --context-id ctx-1 --out ./generated.sas`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			result := studioExportResult{SchemaVersion: cliResultSchemaVersion, Source: source, Reference: path, MediaType: mediaType, OutPath: outPath, InitCode: initCode, WrapperCode: wrapperCode, UserAutoExec: !noAutoExec, ContextID: contextID, SessionID: sessionID, SessionMayBeCreated: source == "compute"}
			fail := func(code string, err error) error {
				result.ErrorCode = code
				result.Error = err.Error()
				return writeStudioExportResult(ioStreams, opts.cfg.Output, result, code)
			}
			if source != "content" && source != "compute" {
				return fail("usage.invalid_source", fmt.Errorf("--source must be content or compute"))
			}
			if strings.TrimSpace(path) == "" {
				return fail("usage.missing_path", fmt.Errorf("--path is required for a %s reference", source))
			}
			if strings.TrimSpace(outPath) == "" {
				return fail("usage.missing_output", fmt.Errorf("--out is required; generated code is always written to a user-specified path"))
			}
			if mediaType == "" {
				if strings.HasSuffix(strings.ToLower(path), ".flw") {
					mediaType = "application/vnd.sas.dataflow"
				} else {
					mediaType = "application/vnd.sas.program"
				}
				result.MediaType = mediaType
			}
			if strings.HasSuffix(outPath, string(filepath.Separator)) {
				return fail("usage.invalid_output", fmt.Errorf("--out must be a file path, not a directory"))
			}
			switch mediaType {
			case "application/vnd.sas.dataflow", "application/vnd.sas.program":
			default:
				return fail("usage.invalid_media_type", fmt.Errorf("--media-type must be application/vnd.sas.dataflow or application/vnd.sas.program, got %q", mediaType))
			}
			if info, statErr := os.Stat(outPath); statErr == nil {
				if info.IsDir() {
					return fail("usage.invalid_output", fmt.Errorf("--out %s is a directory; pass a file path", outPath))
				}
				if !force {
					return fail("output.exists", fmt.Errorf("%s already exists; pass --force to overwrite it", outPath))
				}
			} else if !os.IsNotExist(statErr) {
				return fail("output.write_failed", statErr)
			}

			client, ctx, cancel, cfg, err := newConfiguredClientContext(cmd.Context(), opts.cfg)
			if err != nil {
				return fail("auth.failed", err)
			}
			defer cancel()
			init := initCode
			wrapper := wrapperCode
			autoExec := !noAutoExec
			response, err := client.GetGeneratedCode(ctx, viya.StudioCodeGenerationRequest{
				Reference:    &viya.StudioCodeReference{Type: source, Path: path, MediaType: mediaType},
				InitCode:     &init,
				WrapperCode:  &wrapper,
				UserAutoExec: &autoExec,
				ContextID:    contextID,
				SessionID:    sessionID,
			})
			if err != nil {
				return fail("studio.generate_failed", err)
			}
			if strings.TrimSpace(response.Code) == "" {
				return fail("studio.empty_code", fmt.Errorf("Studio returned no generated code; refusing to write an empty review file"))
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
				return fail("output.write_failed", err)
			}
			var writeErr error
			if force {
				writeErr = writeFileAtomic(outPath, []byte(response.Code), 0o600)
			} else {
				writeErr = writeFileExclusive(outPath, []byte(response.Code), 0o600)
			}
			if writeErr != nil {
				return fail("output.write_failed", writeErr)
			}
			result.OK = true
			result.Bytes = len(response.Code)
			result.SHA256 = sha256Hex(response.Code)
			return writeStudioExportResult(ioStreams, cfg.Output, result, "")
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "Reference type: content or compute")
	cmd.Flags().StringVar(&path, "path", "", "SAS Content or Compute path of the flow or program")
	cmd.Flags().StringVar(&mediaType, "media-type", "", "Source media type: application/vnd.sas.dataflow or application/vnd.sas.program")
	cmd.Flags().StringVar(&outPath, "out", "", "Path for the generated SAS code")
	cmd.Flags().BoolVar(&initCode, "init-code", false, "Include Studio session initialization code")
	cmd.Flags().BoolVar(&wrapperCode, "wrapper-code", false, "Include the Studio request wrapper code")
	cmd.Flags().BoolVar(&noAutoExec, "no-autoexec", false, "Exclude the user autoexec when init code is included")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing --out file")
	cmd.Flags().StringVar(&contextID, "compute-context-id", "", "Compute context used to read a Compute path")
	cmd.Flags().StringVar(&sessionID, "session-id", "", "Existing Compute session used to read a Compute path")
	return cmd
}

func writeStudioExportResult(ioStreams cliIO, output string, result studioExportResult, outcome string) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if err := writeJSON(ioStreams.stdout, result); err != nil {
			return err
		}
	} else {
		if result.OK {
			fmt.Fprintf(ioStreams.stdout, "exported %s (%d bytes) to %s\n", result.Reference, result.Bytes, result.OutPath)
			fmt.Fprintln(ioStreams.stdout, "generated code was written only; it was not executed or deployed")
		} else {
			fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
		}
	}
	if result.OK {
		return nil
	}
	if outcome == "" {
		outcome = "studio.generate_failed"
	}
	return exitError{code: exitCodeFor(outcome)}
}
