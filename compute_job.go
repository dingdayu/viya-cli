package main

import (
	"context"
	"fmt"
	"time"

	"github.com/dingdayu/go-viya"
)

// computeJobOptions controls one Compute job submitted by run or a plan task.
type computeJobOptions struct {
	IncludeOutput bool
	WantLog       bool
	WantListing   bool
	PollInterval  time.Duration
	QCPolicy      string
	IncludeNotes  bool
	// OnSubmitted is called as soon as the service returns a job ID, before
	// waiting. It lets callers persist recovery IDs without a resubmission.
	OnSubmitted func(jobID string)
	// BeforeSubmit is called immediately before the POST that creates a job.
	// If it returns an error, the POST is not sent.
	BeforeSubmit func() error
}

// computeJobResult is the shared job outcome. Execution, SYSCC, QC, and
// evidence stay separate so a completed job with a SAS ERROR is never a pass.
type computeJobResult struct {
	JobID             string          `json:"jobId,omitempty"`
	State             string          `json:"state,omitempty"`
	Status            string          `json:"status,omitempty"`
	JobConditionCode  int             `json:"jobConditionCode"`
	JobConditionKnown bool            `json:"jobConditionKnown"`
	SYSCC             *int            `json:"syscc,omitempty"`
	Log               string          `json:"log,omitempty"`
	Listing           string          `json:"listing,omitempty"`
	Diagnostics       []sasDiagnostic `json:"diagnostics,omitempty"`
	QC                qcSummary       `json:"qc"`
	Evidence          evidenceBundle  `json:"evidence"`
	Warnings          []string        `json:"warnings,omitempty"`
	SubmitAttempted   bool            `json:"-"`
	PreSubmitFailed   bool            `json:"-"`
}

func runComputeJob(ctx context.Context, client *viya.Client, sessionID string, req viya.CreateComputeJobRequest, opts computeJobOptions) (computeJobResult, error) {
	if opts.BeforeSubmit != nil {
		if err := opts.BeforeSubmit(); err != nil {
			return computeJobResult{PreSubmitFailed: true}, err
		}
	}
	job, err := client.CreateComputeJob(ctx, sessionID, req)
	if err != nil {
		return computeJobResult{SubmitAttempted: true}, err
	}
	result := computeJobResult{JobID: job.ID, SubmitAttempted: true}
	if result.JobID == "" {
		return result, fmt.Errorf("Compute service did not return a job ID; this is not a successful submission")
	}
	if opts.OnSubmitted != nil {
		opts.OnSubmitted(result.JobID)
	}
	state, err := waitComputeJob(ctx, client, sessionID, job.ID, opts.PollInterval)
	result.State = state
	if err != nil {
		result.Status = classifyComputeStatus(state, nil, evidencePart{Status: evidenceMissing})
		return result, err
	}
	infoCtx, cancelInfo := context.WithTimeout(context.Background(), 30*time.Second)
	jobInfo, infoErr := client.GetComputeJobInfo(infoCtx, sessionID, job.ID)
	cancelInfo()
	if infoErr == nil {
		if jobInfo.JobConditionKnown {
			result.JobConditionKnown = true
			result.JobConditionCode = jobInfo.JobConditionCode
			code := jobInfo.JobConditionCode
			result.SYSCC = &code
		} else {
			result.Warnings = append(result.Warnings, "jobConditionCode is absent from the Compute job response; SYSCC is unknown, not zero")
		}
	} else {
		result.Warnings = append(result.Warnings, "job condition code (SYSCC) is unknown: "+infoErr.Error())
	}
	wantLog := opts.WantLog || opts.IncludeOutput
	wantListing := opts.WantListing || opts.IncludeOutput
	var collectedDiagnostics []sasDiagnostic
	if wantLog || wantListing {
		evidenceCtx, cancelEvidence := context.WithTimeout(context.Background(), 2*time.Minute)
		evidence, logText, listingText, diagnostics, warnings := collectComputeEvidence(evidenceCtx, client, sessionID, job.ID, wantLog, wantListing)
		cancelEvidence()
		result.Evidence = evidence
		result.Log = logText
		result.Listing = listingText
		collectedDiagnostics = diagnostics
		result.Warnings = append(result.Warnings, warnings...)
	} else {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
	result.Diagnostics = mergeDiagnostics(collectedDiagnostics, parseSASDiagnostics(result.Log, opts.IncludeNotes), opts.IncludeNotes)
	policy := opts.QCPolicy
	if policy == "" {
		policy = qcPolicyErrors
	}
	gate := evaluateComputeGate(result.State, result.Diagnostics, result.Evidence.Log, result.JobConditionKnown, result.JobConditionCode, policy)
	result.Status = gate.Status
	result.QC = gate.QC
	for _, warning := range gate.RemoteWarnings {
		result.Warnings = append(result.Warnings, "remote warning: "+warning)
	}
	if result.QC.Status == qcFailed || (result.Status != statusSucceeded && result.Status != statusWarning) {
		if result.Status == statusWarning {
			result.Warnings = append(result.Warnings, "SAS log or remote job reports warnings")
		}
		return result, fmt.Errorf("compute job %s finished with status %s (QC %s)", job.ID, result.Status, result.QC.Status)
	}
	return result, nil
}
