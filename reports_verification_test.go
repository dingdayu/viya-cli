package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/dingdayu/go-viya"
)

func verificationFixture(t *testing.T, metadata, content string) *viya.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/reports/reports/new-1":
			_, _ = w.Write([]byte(metadata))
		case "/reports/reports/new-1/content":
			_, _ = w.Write([]byte(content))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	baseURL, _ := url.Parse(server.URL)
	return viya.NewClient(t.Context(), viya.WithBaseURL(baseURL))
}

func verificationSpec() reportSpec {
	return reportSpec{
		Name:         "AE Dashboard",
		TargetFolder: "/folders/folders/x",
		OriginalDataSource: &reportDataSource{
			Server: "cas", Library: "Public", Table: "TEMPLATE_TABLE",
		},
		DataSource: &reportDataSource{
			Server: "cas", Library: "Public", Table: "ADAE_SUMMARY",
		},
		Parameters: map[string]string{"P_VALUE": "0.05"},
	}
}

func TestVerifyReportBindingRejectsTitleOnlyTableName(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"title":"ADAE_SUMMARY dashboard","dataSources":[]}`,
	)
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil {
		t.Fatal("verifyReportBinding() error = nil, want title-only table name rejected")
	}
	if verification.Status != "mismatch" || !strings.Contains(err.Error(), "does not bind the requested data source") {
		t.Fatalf("verification=%#v err=%v", verification, err)
	}
}

func TestVerifyReportBindingRejectsSameTableDifferentLibrary(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"dataSources":[{"casResource":{"server":"cas","library":"Other","table":"ADAE_SUMMARY"}}],"parameters":[{"name":"P_VALUE","value":"0.05"}]}`,
	)
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil || verification.Status != "mismatch" {
		t.Fatalf("verification=%#v err=%v, want library mismatch", verification, err)
	}
}

func TestVerifyReportBindingRejectsDifferentParameterValue(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"ADAE_SUMMARY"}}],"parameters":[{"name":"P_VALUE","value":"0.01"}]}`,
	)
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil || verification.Status != "mismatch" || !strings.Contains(err.Error(), "not the requested") {
		t.Fatalf("verification=%#v err=%v, want parameter value mismatch", verification, err)
	}
}

func TestVerifyReportBindingComparesWriteReceiptWithPersistedParameter(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"ADAE_SUMMARY"}}],"parameters":[{"name":"P_VALUE","value":"0.99"}]}`,
	)
	operations := []map[string]any{{"setParameterValue": map[string]any{"name": "P_VALUE", "value": "0.05"}}}
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), operations)
	if err == nil || verification.Status != "mismatch" || !strings.Contains(err.Error(), "write receipt") {
		t.Fatalf("verification=%#v err=%v, want receipt/readback mismatch", verification, err)
	}
}

func TestVerifyReportBindingRequiresPersistedParameter(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"ADAE_SUMMARY"}}]}`,
	)
	operations := []map[string]any{{"setParameterValue": map[string]any{"name": "P_VALUE", "value": "0.05"}}}
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), operations)
	if err == nil || verification.Status != "unverified" || !strings.Contains(err.Error(), "persisted content") {
		t.Fatalf("verification=%#v err=%v, want unverified persisted parameter", verification, err)
	}
}

func TestVerifyReportBindingRejectsResidualTemplateSource(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"dataSources":[
			{"casResource":{"server":"cas","library":"Public","table":"ADAE_SUMMARY"}},
			{"casResource":{"server":"cas","library":"Public","table":"TEMPLATE_TABLE"}}
		],"parameters":[{"name":"P_VALUE","value":"0.05"}]}`,
	)
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil || verification.Status != "mismatch" || !strings.Contains(err.Error(), "still contains the template source") {
		t.Fatalf("verification=%#v err=%v, want residual template source", verification, err)
	}
}

func TestVerifyReportBindingRejectsDifferentReportID(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"other-report","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"dataSources":[]}`,
	)
	_, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil || !strings.Contains(err.Error(), "different object") {
		t.Fatalf("err = %v, want different report ID", err)
	}
}

func TestVerifyReportBindingRequiresStructuredDataSources(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`,
		`{"title":"table ADAE_SUMMARY in text only"}`,
	)
	verification, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil || verification.Status != "unsupported" || !strings.Contains(err.Error(), "structured dataSources") {
		t.Fatalf("verification=%#v err=%v, want unsupported structured content", verification, err)
	}
}

func TestVerifyReportBindingRejectsWrongFolder(t *testing.T) {
	client := verificationFixture(t,
		`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/other"}`,
		`{"dataSources":[]}`,
	)
	_, err := verifyReportBinding(t.Context(), client, "new-1", verificationSpec(), nil)
	if err == nil || !strings.Contains(err.Error(), "not the requested") {
		t.Fatalf("err = %v, want folder mismatch", err)
	}
}
