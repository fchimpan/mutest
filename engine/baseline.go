package engine

const (
	// BaselineHeaderSize is the fixed byte size of the v2 baseline hit header.
	BaselineHeaderSize = 8
	// BaselineSlotSize is the fixed byte size reserved per 1-based MutestID in v2 baseline files.
	BaselineSlotSize = 128
	// BaselineMaxSampleLen is the maximum byte length of each formatted operand sample in a slot.
	BaselineMaxSampleLen = 28

	baselineMagicV1 = 1
	baselineMagicV2 = 2
)

const (
	baselineFlagReached  byte = 1 << 0
	baselineFlagBoundary byte = 1 << 1
	baselineFlagLT       byte = 1 << 2
	baselineFlagGT       byte = 1 << 3
	baselineFlagVaryLHS  byte = 1 << 4
	baselineFlagVaryRHS  byte = 1 << 5
)

// BaselineHit captures runtime telemetry observed for one mutation point
// during VerifyBaseline.
type BaselineHit struct {
	Reached     bool
	BoundaryHit bool   // ordered comparison observed a == b (or constant ordered check had LHS == RHS)
	SawLT       bool   // ordered comparison observed a < b
	SawGT       bool   // ordered comparison observed a > b
	VaryLHS     bool   // ordered comparison observed >= 2 distinct LHS values
	VaryRHS     bool   // ordered comparison observed >= 2 distinct RHS values
	LTA         string // formatted LHS of closest observed a < b sample
	LTB         string // formatted RHS of closest observed a < b sample
	GTA         string // formatted LHS of closest observed a > b sample
	GTB         string // formatted RHS of closest observed a > b sample
}

// ParseBaselineHits decodes a baseline hit file written by mutest_runtime.go.
// It supports both the v2 structured slot format (returning both reached and
// per-ID BaselineHit records) and the legacy v1 byte-per-ID bitmap format
// (returning reached and nil hits). Returns (nil, nil) if no valid header sentinel
// is present (e.g. non-instrumented stub binaries).
func ParseBaselineHits(data []byte) (map[int]bool, map[int]BaselineHit) {
	if len(data) == 0 {
		return nil, nil
	}
	if data[0] == baselineMagicV1 {
		reached := make(map[int]bool)
		for id := 1; id < len(data); id++ {
			if data[id] != 0 {
				reached[id] = true
			}
		}
		return reached, nil
	}
	if len(data) < BaselineHeaderSize || data[0] != baselineMagicV2 || data[1] != 'M' || data[2] != 'U' || data[3] != 'T' {
		return nil, nil
	}

	reached := make(map[int]bool)
	hits := make(map[int]BaselineHit)
	for id := 1; ; id++ {
		off := BaselineHeaderSize + (id-1)*BaselineSlotSize
		if off >= len(data) {
			break
		}
		end := min(len(data), off+BaselineSlotSize)
		slot := data[off:end]
		flags := slot[0]
		if flags == 0 {
			continue
		}
		hit := BaselineHit{
			Reached:     flags&baselineFlagReached != 0,
			BoundaryHit: flags&baselineFlagBoundary != 0,
			SawLT:       flags&baselineFlagLT != 0,
			SawGT:       flags&baselineFlagGT != 0,
			VaryLHS:     flags&baselineFlagVaryLHS != 0,
			VaryRHS:     flags&baselineFlagVaryRHS != 0,
			LTA:         readSlotString(slot, 1),
			LTB:         readSlotString(slot, 30),
			GTA:         readSlotString(slot, 59),
			GTB:         readSlotString(slot, 88),
		}
		if hit.Reached {
			reached[id] = true
		}
		hits[id] = hit
	}
	return reached, hits
}

func readSlotString(slot []byte, pos int) string {
	if pos >= len(slot) {
		return ""
	}
	n := int(slot[pos])
	if n > BaselineMaxSampleLen || pos+1+n > len(slot) {
		return ""
	}
	return string(slot[pos+1 : pos+1+n])
}
