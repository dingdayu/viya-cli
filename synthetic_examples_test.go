package main

import (
	"archive/zip"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/dingdayu/viya-cli/internal/project"
)

func readCSVFile(path string) ([][]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return csv.NewReader(file).ReadAll()
}

func readCSVRecords(t *testing.T, path string) [][]string {
	t.Helper()
	records, err := readCSVFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func normalizeCellValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "." {
		return ""
	}
	return value
}

// verifySyntheticListingCells is the independent SAP check used by the
// synthetic drill: it derives the expected listing cells and denominator from
// the raw snapshot, never from the upstream analysis table.
func verifySyntheticListingCells(rawCSV, cellsCSV string, expectedSubjects, expectedVisits int) error {
	raw, err := readCSVFile(rawCSV)
	if err != nil {
		return err
	}
	cells, err := readCSVFile(cellsCSV)
	if err != nil {
		return err
	}
	if len(raw) < 1 || len(cells) < 1 {
		return os.ErrInvalid
	}
	header := []string{"subject_id", "visit", "value"}
	if strings.Join(cells[0], ",") != strings.Join(header, ",") {
		return os.ErrInvalid
	}
	distinct := map[string]struct{}{}
	var expectedRows [][]string
	for _, row := range raw[1:] {
		if len(row) < 3 {
			return os.ErrInvalid
		}
		distinct[strings.TrimSpace(row[0])] = struct{}{}
		expectedRows = append(expectedRows, []string{strings.TrimSpace(row[0]), strings.TrimSpace(row[1]), normalizeCellValue(row[2])})
	}
	sort.Slice(expectedRows, func(i, j int) bool {
		if expectedRows[i][0] != expectedRows[j][0] {
			return expectedRows[i][0] < expectedRows[j][0]
		}
		return expectedRows[i][1] < expectedRows[j][1]
	})
	if len(distinct) != expectedSubjects || len(expectedRows) != expectedVisits {
		return os.ErrInvalid
	}
	if len(cells)-1 != len(expectedRows) {
		return os.ErrInvalid
	}
	for i, expected := range expectedRows {
		actual := cells[i+1]
		for j := range expected {
			if normalizeCellValue(actual[j]) != expected[j] {
				return os.ErrInvalid
			}
		}
	}
	return nil
}

func readXLSXRows(path string) ([][]string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	files := map[string]*zip.File{}
	for _, file := range archive.File {
		files[file.Name] = file
	}
	var shared struct {
		Items []struct {
			Text string `xml:"t"`
		} `xml:"si"`
	}
	readPart := func(name string, target any) error {
		file := files[name]
		if file == nil {
			return os.ErrInvalid
		}
		reader, err := file.Open()
		if err != nil {
			return err
		}
		defer reader.Close()
		return xml.NewDecoder(reader).Decode(target)
	}
	if file := files["xl/sharedStrings.xml"]; file != nil {
		_ = readPart("xl/sharedStrings.xml", &shared)
	}
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Type   string `xml:"t,attr"`
				Value  string `xml:"v"`
				Inline struct {
					Text string `xml:"t"`
				} `xml:"is"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if err := readPart("xl/worksheets/sheet1.xml", &sheet); err != nil {
		return nil, err
	}
	var rows [][]string
	for _, row := range sheet.Rows {
		var values []string
		for _, cell := range row.Cells {
			value := ""
			switch cell.Type {
			case "inlineStr":
				value = cell.Inline.Text
			case "s":
				var index int
				if _, err := fmt.Sscanf(cell.Value, "%d", &index); err == nil && index >= 0 && index < len(shared.Items) {
					value = shared.Items[index].Text
				}
			default:
				value = cell.Value
			}
			values = append(values, value)
		}
		rows = append(rows, values)
	}
	return rows, nil
}

func verifySyntheticTableCells(rawDemographicsXLSX, tableCellsCSV string) error {
	raw, err := readXLSXRows(rawDemographicsXLSX)
	if err != nil {
		return err
	}
	cells, err := readCSVFile(tableCellsCSV)
	if err != nil {
		return err
	}
	if len(raw) < 2 || len(cells) < 1 || strings.Join(cells[0], ",") != "treatment,n" {
		return os.ErrInvalid
	}
	counts := map[string]int{}
	for _, row := range raw[1:] {
		if len(row) < 2 {
			return os.ErrInvalid
		}
		treatment := strings.TrimSpace(row[1])
		counts[treatment]++
	}
	expected := make([]string, 0, len(counts))
	for key := range counts {
		expected = append(expected, key)
	}
	sort.Strings(expected)
	if len(cells)-1 != len(expected) {
		return os.ErrInvalid
	}
	for i, key := range expected {
		row := cells[i+1]
		if len(row) != 2 || strings.TrimSpace(row[0]) != key {
			return os.ErrInvalid
		}
		n, err := strconv.Atoi(strings.TrimSpace(row[1]))
		if err != nil || n != counts[key] {
			return os.ErrInvalid
		}
	}
	return nil
}

func TestSyntheticExamplesUseActualSnapshotsAndIndependentExpectedCells(t *testing.T) {
	rawVisits := filepath.Join("examples", "raw", "visits_2026-01-01.csv")
	rawDemographics := filepath.Join("examples", "raw", "demographics_2026-01-01.xlsx")
	// Actual snapshots: 4 distinct subjects and 8 visits; XLSX has 4 rows.
	records := readCSVRecords(t, rawVisits)
	distinct := map[string]struct{}{}
	for _, row := range records[1:] {
		distinct[row[0]] = struct{}{}
	}
	if len(distinct) != 4 || len(records)-1 != 8 {
		t.Fatalf("raw visits = %d distinct, %d rows; want 4/8", len(distinct), len(records)-1)
	}
	if discovery := project.DiscoverLocal("xlsx", rawDemographics); discovery.Status != "observed" || discovery.RowCount != 4 {
		t.Fatalf("raw demographics discovery = %#v", discovery)
	}
	// The example programs must read the declared raw snapshots, not datalines.
	for _, file := range []string{"prepare.sas", "table.sas", "listing.sas", "qc.sas"} {
		content, err := os.ReadFile(filepath.Join("examples", "sas", file))
		if err != nil {
			t.Fatal(err)
		}
		lowerContent := strings.ToLower(string(content))
		if strings.Contains(lowerContent, "datalines;") || strings.Contains(lowerContent, "cards;") {
			t.Fatalf("examples/sas/%s still uses datalines/cards instead of project raw snapshots", file)
		}
	}
	qcContent, err := os.ReadFile(filepath.Join("examples", "sas", "qc.sas"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"work.raw_demographics", "work.expected_table", "table_mismatch", "listing_mismatch", "expected_table_count"} {
		if !strings.Contains(string(qcContent), want) {
			t.Fatalf("qc.sas does not independently compare raw-derived table/listing cells using %q", want)
		}
	}
	prepare, _ := os.ReadFile(filepath.Join("examples", "sas", "prepare.sas"))
	if !strings.Contains(string(prepare), "VIYA_INPUT_RAW_VISITS") || !strings.Contains(string(prepare), "VIYA_INPUT_RAW_DEMOGRAPHICS") {
		t.Fatalf("prepare.sas does not read declared raw inputs")
	}
	listing, _ := os.ReadFile(filepath.Join("examples", "sas", "listing.sas"))
	for _, want := range []string{"subject_id", "visit", "value", "t-14-1-2.rtf", "t-14-1-2.cells.csv"} {
		if !strings.Contains(string(listing), want) {
			t.Fatalf("listing.sas missing %q", want)
		}
	}
	shell, _ := os.ReadFile(filepath.Join("examples", "shells", "t-14-1-2.md"))
	if !strings.Contains(string(shell), "subject_id, visit, value") {
		t.Fatalf("listing shell columns changed:\n%s", shell)
	}
	expectedListing := filepath.Join("examples", "expected", "listing-14-1-2.cells.csv")
	expectedTable := filepath.Join("examples", "expected", "table-14-1-1.cells.csv")
	if err := verifySyntheticListingCells(rawVisits, expectedListing, 4, 8); err != nil {
		t.Fatalf("expected listing cells failed independent check: %v", err)
	}
	if err := verifySyntheticTableCells(rawDemographics, expectedTable); err != nil {
		t.Fatalf("expected table cells failed independent check: %v", err)
	}
	// Negative case: a wrong denominator (or a mutated delivered cell) must fail.
	if err := verifySyntheticListingCells(rawVisits, expectedListing, 3, 8); err == nil {
		t.Fatal("independent check accepted the wrong denominator 3")
	}
	mutated := filepath.Join(t.TempDir(), "mutated.cells.csv")
	mutatedContent := strings.Replace(string(mustRead(t, expectedListing)), "S002,V2,\n", "S002,V2,0\n", 1)
	writeFileForTest(t, mutated, mutatedContent)
	if err := verifySyntheticListingCells(rawVisits, mutated, 4, 8); err == nil {
		t.Fatal("independent check accepted a mutated delivered cell")
	}
	negative, err := os.ReadFile(filepath.Join("examples", "sas", "negative-error.sas"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(negative), "ERROR: synthetic negative example") {
		t.Fatalf("negative example does not emit a SAS error: %s", negative)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestSyntheticExamplePlanPreflightsWithMappedLocalSnapshots(t *testing.T) {
	shared, err := filepath.Abs("examples")
	if err != nil {
		t.Fatal(err)
	}
	tfl := t.TempDir()
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", "examples/plan.yaml", "-o", "json",
		"--mount", "shared="+shared, "--mount", "tfl="+tfl)
	if err != nil {
		t.Fatalf("example plan check error = %v; stdout=%s", err, stdout)
	}
	var result planCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || len(result.Tasks) != 4 {
		t.Fatalf("example plan result = %#v", result)
	}
	// No static output file is present yet; inputs are declared raw snapshots.
	var foundRawInput bool
	for _, task := range result.Tasks {
		if task.ID == "prepare" {
			for _, input := range task.Inputs {
				if input.Name == "raw_visits" && input.Status == "present" {
					foundRawInput = true
				}
			}
		}
	}
	if !foundRawInput {
		t.Fatalf("prepare raw input preflight status = %#v", result.Tasks[0].Inputs)
	}
}
