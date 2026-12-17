package main

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/dingdayu/go-viya"
)

// The repository pins the published go-viya v1.1.0. Newer protocol helpers
// (strict versioned Batch requests/receipts and bounded Compute file reads)
// are available in a candidate SDK that is validated through a temporary
// go.work. This adapter calls those typed SDK methods when the linked SDK
// exposes them and keeps the v1.1.0 build path fully functional otherwise. It
// never issues raw REST requests itself.
const (
	batchAdapterAuto = "auto"
	batchAdapterV1   = "rest-v1"
	batchAdapterV2   = "rest-v2"
)

type batchRequestPlan struct {
	Adapter            string
	Version            int
	Request            viya.SubmitBatchJobRequest
	RequestContentType string
}

func normalizeBatchAdapter(value string) (string, error) {
	adapter := strings.ToLower(strings.TrimSpace(value))
	switch adapter {
	case "", batchAdapterAuto:
		return batchAdapterAuto, nil
	case batchAdapterV1, batchAdapterV2:
		return adapter, nil
	default:
		return "", fmt.Errorf("unsupported --batch-adapter %q; use auto, rest-v1, or rest-v2 (no silent adapter switch is allowed)", value)
	}
}

func validateRemLogPath(value string) error {
	if value == "" {
		return nil
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("--rem-log-path must not contain NUL or newline characters")
	}
	if utf8.RuneCountInString(value) > 1000 {
		return fmt.Errorf("--rem-log-path must not exceed 1000 characters")
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("--rem-log-path is empty")
	}
	if strings.HasPrefix(value, "/") {
		if strings.Contains(value, `\`) {
			return fmt.Errorf("--rem-log-path %q is a Pod absolute path and must use forward slashes", value)
		}
		for _, segment := range strings.Split(value, "/") {
			if segment == ".." || segment == "." {
				return fmt.Errorf("--rem-log-path %q must not contain dot segments", value)
			}
		}
		if strings.HasSuffix(value, "/") {
			return fmt.Errorf("--rem-log-path %q must name a file, not a directory", value)
		}
		return nil
	}
	if strings.ContainsAny(value, `/\`) {
		return fmt.Errorf("--rem-log-path %q must be either an absolute Pod path (starting with /) or a bare file name relative to the remote output directory", value)
	}
	if value == "." || value == ".." {
		return fmt.Errorf("--rem-log-path %q must name a file", value)
	}
	return nil
}

func validateBatchNativePathFlag(flag, value string) error {
	if value == "" {
		return nil
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("--%s must not contain NUL or newline characters", flag)
	}
	if utf8.RuneCountInString(value) > 1000 {
		return fmt.Errorf("--%s must not exceed 1000 characters", flag)
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("--%s is empty", flag)
	}
	for _, segment := range strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == ".." {
			return fmt.Errorf("--%s %q must not contain .. segments", flag, value)
		}
	}
	return nil
}

func validateBatchRequestOptions(adapterValue, remLogPath, listFile, outputDir string) (string, error) {
	adapter, err := normalizeBatchAdapter(adapterValue)
	if err != nil {
		return "", err
	}
	if err := validateRemLogPath(remLogPath); err != nil {
		return "", err
	}
	if err := validateBatchNativePathFlag("list-file", listFile); err != nil {
		return "", err
	}
	if err := validateBatchNativePathFlag("output-dir", outputDir); err != nil {
		return "", err
	}
	hasV2Fields := strings.TrimSpace(remLogPath) != "" || strings.TrimSpace(listFile) != "" || strings.TrimSpace(outputDir) != ""
	if adapter == batchAdapterV1 && hasV2Fields {
		return "", fmt.Errorf("Batch REST v1 request does not accept v2-only fields (--rem-log-path/--list-file/--output-dir); use --batch-adapter auto or rest-v2")
	}
	return adapter, nil
}

func submissionStatusFromOutcome(outcome string) string {
	switch outcome {
	case "succeeded":
		return submissionAccepted
	case "rejected":
		return submissionRejected
	case "not_sent":
		return submissionNotSubmitted
	default:
		return submissionUnknown
	}
}

// buildBatchJobRequest selects v1 or v2 before any network request and never
// places v2-only fields (logFile/listFile/outputDir) into a v1 request.
func buildBatchJobRequest(fileSetID, contextID, programName, jobName, sasOptions, remLogPath, listFile, outputDir string, watchOutput bool, adapterValue string) (batchRequestPlan, error) {
	adapter, err := validateBatchRequestOptions(adapterValue, remLogPath, listFile, outputDir)
	if err != nil {
		return batchRequestPlan{}, err
	}
	hasV2Fields := strings.TrimSpace(remLogPath) != "" || strings.TrimSpace(listFile) != "" || strings.TrimSpace(outputDir) != ""
	version := 1
	switch adapter {
	case batchAdapterV1:
		version = 1
	case batchAdapterV2:
		version = 2
	default:
		if hasV2Fields {
			version = 2
		}
	}
	req := viya.SubmitBatchJobRequest{
		FileSetID:      strings.TrimSpace(fileSetID),
		SASProgramName: programName,
		SASOptions:     sasOptions,
		WatchOutput:    watchOutput,
		Version:        version,
		LauncherOptions: viya.LauncherOptions{
			BatchContextID: contextID,
			JobName:        jobName,
		},
	}
	if version == 2 {
		req.LogFile = remLogPath
		req.ListFile = listFile
		req.OutputDir = outputDir
	}
	if err := validateBatchJobRequestLocal(req); err != nil {
		return batchRequestPlan{}, err
	}
	plan := batchRequestPlan{Adapter: adapter, Version: version, Request: req}
	if version == 2 {
		plan.RequestContentType = "application/vnd.sas.batch.job.request.sas.batch+json;version=2"
	} else {
		plan.RequestContentType = "application/vnd.sas.batch.job.request.sas.batch+json;version=1"
	}
	return plan, nil
}

// validateBatchJobRequestLocal mirrors the strict SDK validation so an invalid
// request is rejected before any HTTP request even with the pinned v1.1.0 SDK.
func validateBatchJobRequestLocal(r viya.SubmitBatchJobRequest) error {
	switch r.Version {
	case 1, 2:
	default:
		return fmt.Errorf("batch job request version must be 1 or 2")
	}
	if strings.TrimSpace(r.FileSetID) == "" {
		return fmt.Errorf("fileSetId must not be empty")
	}
	if strings.TrimSpace(r.LauncherOptions.BatchContextID) == "" {
		return fmt.Errorf("launcherOptions.batchContextId must not be empty")
	}
	if strings.TrimSpace(r.SASProgramName) == "" {
		return fmt.Errorf("sasProgramName must not be empty")
	}
	if r.RestartType != "" {
		switch r.RestartType {
		case "job", "label", "none", "step":
		default:
			return fmt.Errorf("restartType must be job, label, none, or step")
		}
	}
	if r.Version == 1 {
		if strings.TrimSpace(r.LogFile) != "" {
			return fmt.Errorf("logFile requires batch job request version 2")
		}
		if strings.TrimSpace(r.ListFile) != "" {
			return fmt.Errorf("listFile requires batch job request version 2")
		}
		if strings.TrimSpace(r.OutputDir) != "" {
			return fmt.Errorf("outputDir requires batch job request version 2")
		}
	}
	for _, field := range []struct {
		name  string
		value string
		max   int
	}{
		{"sasOptions", r.SASOptions, 1000},
		{"logFile", r.LogFile, 1000},
		{"listFile", r.ListFile, 1000},
		{"outputDir", r.OutputDir, 1000},
		{"launcherOptions.jobName", r.LauncherOptions.JobName, 100},
		{"launcherOptions.requiredResources", r.LauncherOptions.RequiredResources, 500},
		{"launcherOptions.workloadQueueName", r.LauncherOptions.WorkloadQueueName, 250},
	} {
		if utf8.RuneCountInString(field.value) > field.max {
			return fmt.Errorf("%s must not exceed %d characters", field.name, field.max)
		}
	}
	return nil
}

type sdkBatchSubmitResult struct {
	Outcome            string // succeeded, rejected, unknown, not_sent
	Job                viya.BatchJob
	JobID              string
	RequestID          string
	StatusCode         int
	RequestContentType string
	UsedReceipt        bool
}

func sdkMethod(client *viya.Client, name string) (reflect.Value, bool) {
	if client == nil {
		return reflect.Value{}, false
	}
	method := reflect.ValueOf(client).MethodByName(name)
	if !method.IsValid() {
		return reflect.Value{}, false
	}
	return method, true
}

func sdkField(value reflect.Value, name string) (reflect.Value, bool) {
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return reflect.Value{}, false
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return reflect.Value{}, false
	}
	field := value.FieldByName(name)
	if !field.IsValid() {
		return reflect.Value{}, false
	}
	return field, true
}

func sdkStringField(value reflect.Value, name string) string {
	field, ok := sdkField(value, name)
	if !ok {
		return ""
	}
	if field.Kind() == reflect.String {
		return field.String()
	}
	if field.Kind() == reflect.Int || field.Kind() == reflect.Int64 {
		return fmt.Sprint(field.Int())
	}
	return ""
}

func sdkIntField(value reflect.Value, name string) int {
	field, ok := sdkField(value, name)
	if !ok {
		return 0
	}
	if field.Kind() == reflect.Int || field.Kind() == reflect.Int64 {
		return int(field.Int())
	}
	return 0
}

func sdkBoolField(value reflect.Value, name string) bool {
	field, ok := sdkField(value, name)
	if !ok {
		return false
	}
	if field.Kind() == reflect.Bool {
		return field.Bool()
	}
	return false
}

func sdkCallResult(method reflect.Value, args ...reflect.Value) ([]reflect.Value, error) {
	var out []reflect.Value
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				out = nil
				_ = recovered
			}
		}()
		out = method.Call(args)
	}()
	if len(out) == 0 {
		return nil, fmt.Errorf("SDK method returned no values")
	}
	last := out[len(out)-1]
	if last.IsValid() && last.Type().Implements(reflect.TypeOf((*error)(nil)).Elem()) {
		if !last.IsNil() {
			return out, last.Interface().(error)
		}
		return out[:len(out)-1], nil
	}
	return out, nil
}

// submitBatchJobWithSDK calls the candidate typed receipt API when the linked
// SDK exposes it and falls back to the published v1.1.0 CreateBatchJob. The
// request has already passed local strict validation; the POST is never
// retried.
func submitBatchJobWithSDK(ctx context.Context, client *viya.Client, plan batchRequestPlan) (sdkBatchSubmitResult, error) {
	result := sdkBatchSubmitResult{Outcome: "not_sent", RequestContentType: plan.RequestContentType}
	if method, ok := sdkMethod(client, "CreateBatchJobWithReceipt"); ok {
		values, err := sdkCallResult(method, reflect.ValueOf(ctx), reflect.ValueOf(plan.Request))
		if len(values) == 0 {
			result.Outcome = "not_sent"
			if err == nil {
				err = fmt.Errorf("candidate SDK CreateBatchJobWithReceipt returned no receipt")
			}
			return result, err
		}
		receipt := values[0]
		result.UsedReceipt = true
		result.Outcome = sdkStringField(receipt, "Outcome")
		if result.Outcome == "" {
			result.Outcome = "unknown"
		}
		result.JobID = sdkStringField(receipt, "JobID")
		result.RequestID = sdkStringField(receipt, "RequestID")
		result.StatusCode = sdkIntField(receipt, "StatusCode")
		if contentType := sdkStringField(receipt, "RequestContentType"); contentType != "" {
			result.RequestContentType = contentType
		}
		if jobField, ok := sdkField(receipt, "Job"); ok && jobField.CanInterface() {
			if job, ok := jobField.Interface().(viya.BatchJob); ok {
				result.Job = job
			}
		}
		if result.JobID == "" {
			result.JobID = result.Job.ID
		}
		return result, err
	}

	// Pinned v1.1.0 fallback. The request is strict-validated above; v1 never
	// carries v2 fields because buildBatchJobRequest cleared/rejected them.
	job, err := client.CreateBatchJob(ctx, plan.Request)
	result.Job = job
	result.JobID = job.ID
	if err != nil {
		status := classifySubmitError(err)
		switch status {
		case submissionRejected:
			result.Outcome = "rejected"
		default:
			result.Outcome = "unknown"
		}
		if apiErr, ok := viya.AsAPIError(err); ok {
			result.StatusCode = apiErr.StatusCode
			result.RequestID = apiErr.RequestID
		}
		return result, err
	}
	if strings.TrimSpace(job.ID) == "" {
		result.Outcome = "unknown"
		return result, fmt.Errorf("Batch service accepted the request but did not return a job ID")
	}
	result.Outcome = "succeeded"
	return result, nil
}

type sdkJobExecutionLog struct {
	JobID          string
	State          string
	Location       string
	Status         string
	Available      bool
	Content        string
	Reason         string
	ContentType    string
	ContentLength  int64
	BytesRead      int64
	BytesLimit     int64
	ContentRange   string
	ETag           string
	Complete       bool
	ResolvedTarget string
	UsedBounded    bool
}

func sdkInt64Field(value reflect.Value, name string) int64 {
	field, ok := sdkField(value, name)
	if !ok {
		return 0
	}
	switch field.Kind() {
	case reflect.Int, reflect.Int64:
		return field.Int()
	case reflect.Int32:
		return int64(field.Int())
	}
	return 0
}

// getJobExecutionJobLog calls the candidate SDK's bounded media-type-aware log
// reader when linked and falls back to the published v1.1.0 method otherwise.
func getJobExecutionJobLog(ctx context.Context, client *viya.Client, jobID string) (sdkJobExecutionLog, error) {
	var result sdkJobExecutionLog
	if method, ok := sdkMethod(client, "GetJobExecutionJobLogInfoBounded"); ok {
		// Use a local byte limit so this file compiles with go-viya v1.1.0,
		// which does not define the candidate constant.
		values, err := sdkCallResult(method, reflect.ValueOf(ctx), reflect.ValueOf(jobID), reflect.ValueOf(int64(4<<20)))
		if len(values) == 0 {
			if err == nil {
				err = fmt.Errorf("Job Execution log reader returned no value")
			}
			return result, err
		}
		value := values[0]
		result = sdkJobExecutionLog{
			JobID:          sdkStringField(value, "JobID"),
			State:          sdkStringField(value, "State"),
			Location:       sdkStringField(value, "Location"),
			Status:         sdkStringField(value, "Status"),
			Available:      sdkBoolField(value, "Available"),
			Content:        sdkStringField(value, "Content"),
			Reason:         sdkStringField(value, "Reason"),
			ContentType:    sdkStringField(value, "ContentType"),
			ContentLength:  sdkInt64Field(value, "ContentLength"),
			BytesRead:      sdkInt64Field(value, "BytesRead"),
			BytesLimit:     sdkInt64Field(value, "BytesLimit"),
			ContentRange:   sdkStringField(value, "ContentRange"),
			ETag:           sdkStringField(value, "ETag"),
			Complete:       sdkBoolField(value, "Complete"),
			ResolvedTarget: sdkStringField(value, "ResolvedTarget"),
			UsedBounded:    true,
		}
		return result, err
	}
	info, err := client.GetJobExecutionJobLogInfo(ctx, jobID)
	result = sdkJobExecutionLog{
		JobID: info.JobID, State: info.State, Location: info.Location,
		Available: info.Available, Content: info.Content, Reason: info.Reason,
	}
	return result, err
}

type sdkComputeFileProperties struct {
	Name        string
	Path        string
	IsDirectory bool
	Size        int64
}

type sdkComputeFileContent struct {
	Content       []byte
	ContentType   string
	ContentLength int64
	BytesRead     int64
	ContentRange  string
	ETag          string
	StatusCode    int
	Complete      bool
}

func sdkSupportsComputeFileRead(client *viya.Client) bool {
	if _, ok := sdkMethod(client, "GetComputeFileContentBounded"); !ok {
		return false
	}
	return true
}

func sdkTypeSupportsComputeFileRead() bool {
	clientType := reflect.TypeOf((*viya.Client)(nil))
	_, ok := clientType.MethodByName("GetComputeFileContentBounded")
	return ok
}

func sdkTypeSupportsBatchReceipt() bool {
	clientType := reflect.TypeOf((*viya.Client)(nil))
	_, ok := clientType.MethodByName("CreateBatchJobWithReceipt")
	return ok
}

func sdkGetComputeFileProperties(ctx context.Context, client *viya.Client, sessionID, filePath string) (sdkComputeFileProperties, error) {
	var info sdkComputeFileProperties
	method, ok := sdkMethod(client, "GetComputeFileProperties")
	if !ok {
		return info, fmt.Errorf("linked SDK does not expose Compute file properties")
	}
	values, err := sdkCallResult(method, reflect.ValueOf(ctx), reflect.ValueOf(sessionID), reflect.ValueOf(filePath))
	if len(values) == 0 {
		if err == nil {
			err = fmt.Errorf("Compute file properties returned no value")
		}
		return info, err
	}
	value := values[0]
	info.Name = sdkStringField(value, "Name")
	info.Path = sdkStringField(value, "Path")
	info.IsDirectory = sdkBoolField(value, "IsDirectory")
	info.Size = int64(sdkIntField(value, "Size"))
	return info, err
}

func sdkGetComputeFileContentBounded(ctx context.Context, client *viya.Client, sessionID, filePath string, maxBytes int64) (sdkComputeFileContent, error) {
	var content sdkComputeFileContent
	method, ok := sdkMethod(client, "GetComputeFileContentBounded")
	if !ok {
		return content, fmt.Errorf("linked SDK does not expose bounded Compute file reads")
	}
	values, err := sdkCallResult(method, reflect.ValueOf(ctx), reflect.ValueOf(sessionID), reflect.ValueOf(filePath), reflect.ValueOf(maxBytes))
	if len(values) == 0 {
		if err == nil {
			err = fmt.Errorf("Compute file content read returned no value")
		}
		return content, err
	}
	value := values[0]
	if field, ok := sdkField(value, "Content"); ok && field.IsValid() && field.CanInterface() {
		if bytesValue, ok := field.Interface().([]byte); ok {
			content.Content = bytesValue
		}
	}
	content.ContentType = sdkStringField(value, "ContentType")
	content.ContentLength = int64(sdkIntField(value, "ContentLength"))
	content.BytesRead = int64(sdkIntField(value, "BytesRead"))
	content.ContentRange = sdkStringField(value, "ContentRange")
	content.ETag = sdkStringField(value, "ETag")
	content.StatusCode = sdkIntField(value, "StatusCode")
	content.Complete = sdkBoolField(value, "Complete")
	return content, err
}
