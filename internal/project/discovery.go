package project

import (
	"archive/zip"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Discovery reports the row-free result of inspecting a declared raw snapshot.
// Declaration is always "manifest"; Status is "observed" when the local file
// was actually parsed, or "uncheckable"/"missing"/"unreadable" when it could
// not be checked. Record values are never returned.
type Discovery struct {
	Declaration string            `json:"declaration"`
	Status      string            `json:"status"`
	Reason      string            `json:"reason,omitempty"`
	Format      string            `json:"format,omitempty"`
	Sheet       string            `json:"sheet,omitempty"`
	RowCount    int64             `json:"rowCount,omitempty"`
	ColumnCount int               `json:"columnCount,omitempty"`
	Columns     []DiscoveryColumn `json:"columns,omitempty"`
}

type DiscoveryColumn struct {
	Name    string `json:"name"`
	Label   string `json:"label,omitempty"`
	Type    string `json:"type,omitempty"`
	Missing int64  `json:"missing"`
}

// DiscoverLocal inspects a local CSV or XLSX snapshot without returning any
// row records. Other formats (for example sas7bdat) require an authorized SAS
// probe and are reported as uncheckable offline.
func DiscoverLocal(format, localPath string) Discovery {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = strings.TrimPrefix(strings.ToLower(filepath.Ext(localPath)), ".")
	}
	result := Discovery{Declaration: "manifest", Format: format}
	switch format {
	case "csv":
		return discoverCSV(localPath, result)
	case "xlsx", "xls":
		if format == "xls" {
			return Discovery{Declaration: "manifest", Status: "uncheckable", Format: format, Reason: "legacy .xls discovery is not supported offline; convert to .xlsx or use an authorized SAS probe"}
		}
		return discoverXLSX(localPath, result)
	case "sas7bdat", "sas7bvew", "xpt", "sas":
		return Discovery{Declaration: "manifest", Status: "uncheckable", Format: format, Reason: "field discovery for " + format + " requires an authorized SAS probe; offline check does not execute SAS"}
	default:
		return Discovery{Declaration: "manifest", Status: "uncheckable", Format: format, Reason: "no offline row-free discovery is implemented for format " + format}
	}
}

func discoverCSV(localPath string, result Discovery) Discovery {
	file, err := os.Open(localPath)
	if err != nil {
		if os.IsNotExist(err) {
			result.Status = "missing"
		} else {
			result.Status = "unreadable"
		}
		result.Reason = err.Error()
		return result
	}
	defer file.Close()
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		result.Status = "unreadable"
		result.Reason = "read CSV header: " + err.Error()
		return result
	}
	columns := make([]DiscoveryColumn, len(header))
	for i, name := range header {
		columns[i] = DiscoveryColumn{Name: strings.TrimSpace(name), Type: "string"}
	}
	numeric := make([]bool, len(header))
	for i := range numeric {
		numeric[i] = true
	}
	var rows int64
	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			result.Status = "unreadable"
			result.Reason = "read CSV row: " + readErr.Error()
			return result
		}
		rows++
		for i := range columns {
			if i >= len(record) || strings.TrimSpace(record[i]) == "" {
				columns[i].Missing++
				continue
			}
			if numeric[i] {
				if _, parseErr := strconv.ParseFloat(strings.TrimSpace(record[i]), 64); parseErr != nil {
					numeric[i] = false
				}
			}
		}
	}
	for i := range columns {
		if numeric[i] && columns[i].Missing < rows {
			columns[i].Type = "numeric"
		}
	}
	result.Status = "observed"
	result.RowCount = rows
	result.ColumnCount = len(columns)
	result.Columns = columns
	return result
}

type xlsxWorkbook struct {
	Sheets []struct {
		Name string `xml:"name,attr"`
		RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
	} `xml:"sheets>sheet"`
}

type xlsxRelationships struct {
	Items []struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

type xlsxSharedStrings struct {
	Items []struct {
		Text string `xml:"t"`
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	} `xml:"si"`
}

type xlsxWorksheet struct {
	Rows []struct {
		Cells []struct {
			Ref    string `xml:"r,attr"`
			Type   string `xml:"t,attr"`
			Value  string `xml:"v"`
			Inline struct {
				Text string `xml:"t"`
				Runs []struct {
					Text string `xml:"t"`
				} `xml:"r"`
			} `xml:"is"`
		} `xml:"c"`
	} `xml:"sheetData>row"`
}

func discoverXLSX(localPath string, result Discovery) Discovery {
	archive, err := zip.OpenReader(localPath)
	if err != nil {
		if os.IsNotExist(err) {
			result.Status = "missing"
		} else {
			result.Status = "unreadable"
		}
		result.Reason = err.Error()
		return result
	}
	defer archive.Close()
	files := map[string]*zip.File{}
	for _, file := range archive.File {
		files[file.Name] = file
	}
	readXML := func(name string, target any) error {
		file, ok := files[name]
		if !ok {
			return fmt.Errorf("xlsx part %s is missing", name)
		}
		reader, err := file.Open()
		if err != nil {
			return err
		}
		defer reader.Close()
		return xml.NewDecoder(reader).Decode(target)
	}
	var workbook xlsxWorkbook
	if err := readXML("xl/workbook.xml", &workbook); err != nil {
		result.Status = "unreadable"
		result.Reason = "parse xlsx workbook: " + err.Error()
		return result
	}
	if len(workbook.Sheets) == 0 {
		result.Status = "unreadable"
		result.Reason = "xlsx workbook has no sheets"
		return result
	}
	sheetName := workbook.Sheets[0].Name
	sheetPath := "xl/worksheets/sheet1.xml"
	var rels xlsxRelationships
	if err := readXML("xl/_rels/workbook.xml.rels", &rels); err == nil {
		for _, rel := range rels.Items {
			if rel.ID == workbook.Sheets[0].RID {
				target := strings.TrimPrefix(rel.Target, "/")
				if strings.HasPrefix(target, "xl/") {
					sheetPath = target
				} else {
					sheetPath = "xl/" + target
				}
				break
			}
		}
	}
	var shared xlsxSharedStrings
	_ = readXML("xl/sharedStrings.xml", &shared)
	var sheet xlsxWorksheet
	if err := readXML(sheetPath, &sheet); err != nil {
		result.Status = "unreadable"
		result.Reason = "parse xlsx worksheet: " + err.Error()
		return result
	}
	sharedText := func(item struct {
		Text string `xml:"t"`
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	}) string {
		if item.Text != "" {
			return item.Text
		}
		var builder strings.Builder
		for _, run := range item.Runs {
			builder.WriteString(run.Text)
		}
		return builder.String()
	}
	cellText := func(cell struct {
		Ref    string `xml:"r,attr"`
		Type   string `xml:"t,attr"`
		Value  string `xml:"v"`
		Inline struct {
			Text string `xml:"t"`
			Runs []struct {
				Text string `xml:"t"`
			} `xml:"r"`
		} `xml:"is"`
	}) string {
		switch cell.Type {
		case "inlineStr":
			return cell.Inline.Text
		case "s":
			index, err := strconv.Atoi(strings.TrimSpace(cell.Value))
			if err == nil && index >= 0 && index < len(shared.Items) {
				return sharedText(shared.Items[index])
			}
			return ""
		case "b":
			if cell.Value == "1" {
				return "TRUE"
			}
			return "FALSE"
		default:
			return cell.Value
		}
	}
	if len(sheet.Rows) == 0 {
		result.Status = "unreadable"
		result.Reason = "xlsx sheet is empty"
		return result
	}
	// Determine columns from the header row; cell references give the column
	// index so sparse cells are counted as missing.
	columnIndex := func(ref string) int {
		index := 0
		for _, r := range ref {
			if r >= 'A' && r <= 'Z' {
				index = index*26 + int(r-'A'+1)
			} else if r >= 'a' && r <= 'z' {
				index = index*26 + int(r-'a'+1)
			} else {
				break
			}
		}
		if index == 0 {
			return -1
		}
		return index - 1
	}
	var columns []DiscoveryColumn
	numeric := []bool{}
	firstRow := true
	var rows int64
	for _, row := range sheet.Rows {
		if firstRow {
			firstRow = false
			maxCol := -1
			values := map[int]string{}
			for i, cell := range row.Cells {
				idx := columnIndex(cell.Ref)
				if idx < 0 {
					idx = i
				}
				if idx > maxCol {
					maxCol = idx
				}
				values[idx] = strings.TrimSpace(cellText(cell))
			}
			columns = make([]DiscoveryColumn, maxCol+1)
			numeric = make([]bool, maxCol+1)
			for i := range columns {
				columns[i] = DiscoveryColumn{Name: values[i], Type: "string"}
				numeric[i] = true
			}
			continue
		}
		rows++
		seen := map[int]bool{}
		for i, cell := range row.Cells {
			idx := columnIndex(cell.Ref)
			if idx < 0 {
				idx = i
			}
			if idx >= len(columns) {
				continue
			}
			seen[idx] = true
			value := strings.TrimSpace(cellText(cell))
			if value == "" {
				columns[idx].Missing++
				continue
			}
			if numeric[idx] {
				if _, err := strconv.ParseFloat(value, 64); err != nil {
					numeric[idx] = false
				}
			}
		}
		for i := range columns {
			if !seen[i] {
				columns[i].Missing++
			}
		}
	}
	for i := range columns {
		if numeric[i] && columns[i].Missing < rows {
			columns[i].Type = "numeric"
		}
	}
	result.Status = "observed"
	result.Sheet = sheetName
	result.RowCount = rows
	result.ColumnCount = len(columns)
	result.Columns = columns
	return result
}
