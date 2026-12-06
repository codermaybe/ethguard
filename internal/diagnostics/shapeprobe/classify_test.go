package shapeprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClassifyFieldsSeparatesCoreAndWholeUnknownValues(t *testing.T) {
	samples := []FieldSample{
		{SourceID: "s1", Result: json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.1,0.2],"vendor":{"mode":"fast"}}`)},
		{SourceID: "s2", Result: json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.1,0.2],"vendor":{"mode":"fast"}}`)},
		{SourceID: "s3", Result: json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.1,0.2],"vendor":{"mode":"safe"}}`)},
	}
	classification, err := ClassifyFields("eth_feeHistory", samples)
	if err != nil {
		t.Fatal(err)
	}
	if !hasField(classification.Core, "/oldestBlock") || !hasField(classification.Core, "/baseFeePerGas/0") {
		t.Fatalf("standard fields were not classified as Core: %#v", classification.Core)
	}
	if !hasField(classification.Extensions, "/vendor") {
		t.Fatalf("accepted shared extension missing: %#v", classification.Extensions)
	}
	if len(classification.Extensions) != 2 {
		t.Fatalf("raw variants missing: %+v", classification.Extensions)
	}

}

func TestClassifyFieldsRetainsEveryDivergentUnknownValue(t *testing.T) {
	samples := []FieldSample{
		{SourceID: "s1", Result: json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x1"],"gasUsedRatio":[0.1],"vendor":"a"}`)},
		{SourceID: "s2", Result: json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x1"],"gasUsedRatio":[0.1],"vendor":"b"}`)},
		{SourceID: "s3", Result: json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x1"],"gasUsedRatio":[0.1],"vendor":"c"}`)},
	}
	classification, err := ClassifyFields("eth_feeHistory", samples)
	if err != nil {
		t.Fatal(err)
	}
	if len(classification.Extensions) != 3 {
		t.Fatalf("divergent raw variants missing: %+v", classification.Extensions)
	}

}

func TestClassifyFieldsUsesScalarRootAsCore(t *testing.T) {
	classification, err := ClassifyFields("eth_chainId", []FieldSample{
		{SourceID: "s1", Result: json.RawMessage(`"0x1"`)},
		{SourceID: "s2", Result: json.RawMessage(`"0x1"`)},
		{SourceID: "s3", Result: json.RawMessage(`"0x1"`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasField(classification.Core, "") {
		t.Fatalf("scalar root was not classified as Core: %#v", classification.Core)
	}
}

func TestClassifyFieldsReportsUnavailableSourcesWithoutVoting(t *testing.T) {
	classification, err := ClassifyFields("eth_chainId", []FieldSample{
		{SourceID: "s1", Result: json.RawMessage(`"0x1"`)},
		{SourceID: "s2", Result: json.RawMessage(`"0x1"`)},
		{SourceID: "s3"},
		{SourceID: "s4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasField(classification.Core, "") || len(classification.Problems) != 2 {
		t.Fatalf("observed inventory/unavailable sources: %+v", classification)
	}

}

func hasField(fields []ObservedField, path string) bool {
	for _, field := range fields {
		if field.Path == path {
			return true
		}
	}
	return false
}

func TestReportIncludesFieldClassification(t *testing.T) {
	meta := Meta{BatchID: "test", BlockHeight: "0x10", BlockHeightDecimal: 16, LogsWindow: LogsWindowAt(16), Note: ReproductionNote}
	index, records := feeObservations(t)
	text, err := RenderReport(meta, index, records)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "字段分类（逐源原始值清单，不作字段投票）") {
		t.Fatalf("classification section missing:\n%s", text)
	}
}
