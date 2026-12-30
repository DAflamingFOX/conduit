package protocol

import (
	"math"
	"testing"
)

func TestReportUsage(t *testing.T) {
	valid := Report{Usage: &Usage{CPUPercent: 0, MemoryBytes: 1}}
	if err := ValidateReport(valid); err != nil {
		t.Fatalf("valid usage: %v", err)
	}
	valid.Usage = &Usage{CPUPercent: 100, MemoryBytes: 1 << 40}
	if err := ValidateReport(valid); err != nil {
		t.Fatalf("valid usage upper bound: %v", err)
	}
	if err := ValidateReport(Report{}); err != nil {
		t.Fatalf("nil usage: %v", err)
	}
	for _, usage := range []*Usage{
		{CPUPercent: -0.1, MemoryBytes: 1},
		{CPUPercent: 100.1, MemoryBytes: 1},
		{CPUPercent: math.NaN(), MemoryBytes: 1},
		{CPUPercent: math.Inf(1), MemoryBytes: 1},
		{CPUPercent: 10, MemoryBytes: 0},
		{CPUPercent: 10, MemoryBytes: -1},
	} {
		if err := ValidateReport(Report{Usage: usage}); err == nil {
			t.Fatalf("accepted invalid usage: %+v", usage)
		}
	}
}
