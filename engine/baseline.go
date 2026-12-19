package engine

const (
	// BaselineHeaderSize is the byte offset where per-ID slots begin in v2 baseline files.
	// Bytes 0..3 hold the magic [2, 'M', 'U', 'T']; byte 4 is a write-once poison flag
	// set to non-zero if any runtime WriteAt fails; bytes 5..7 are reserved.
	BaselineHeaderSize = 8
	// BaselineMagicSize is the minimum valid byte length of an unpoisoned v2 header
	// (when zero mutation points were reached during baseline).
	BaselineMagicSize = 4
	// BaselinePoisonOffset is the header byte offset set to non-zero on I/O write failure.
	BaselinePoisonOffset = 4
	// BaselineSlotSize is the fixed byte size reserved per 1-based MutestID in v2 baseline files.
	BaselineSlotSize = 192
	// BaselineSampleOffset is the byte offset within a slot where formatted operand samples start.
	// Bytes 0..7 of each slot are dedicated write-once monotonic flag bytes so concurrent
	// goroutines or TestHelperProcess child processes flushing samples never overwrite flags.
	BaselineSampleOffset = 8
	// BaselineMaxSampleLen is the maximum byte length of each formatted operand sample in a slot.
	BaselineMaxSampleLen = 28
	// BaselineCallExpOffset is the byte offset within a slot where 50 write-once power-of-2
	// call-count exponent markers (k = 0..49 for 2^k observed calls) are stored.
	BaselineCallExpOffset = 128
	// BaselineCallExpCount is the number of power-of-2 exponent buckets per slot (0..49),
	// capping CallBound at 2^50 so downstream multipliers never overflow uint64.
	BaselineCallExpCount = 50

	baselineMagicV1 = 1
	baselineMagicV2 = 2
)

const (
	baselineSlotByteReached  = 0
	baselineSlotByteBoundary = 1
	baselineSlotByteLT       = 2
	baselineSlotByteGT       = 3
	baselineSlotByteVaryLHS  = 4
	baselineSlotByteVaryRHS  = 5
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
	CallBound   uint64 // strict power-of-2 upper bound on total baseline executions of this site
	LTA         string // formatted LHS of closest observed a < b sample
	LTB         string // formatted RHS of closest observed a < b sample
	GTA         string // formatted LHS of closest observed a > b sample
	GTB         string // formatted RHS of closest observed a > b sample
}

// ParseBaselineHits decodes a baseline hit file written by mutest_runtime.go.
// It supports both the v2 write-once slot format (returning both reached and
// per-ID BaselineHit records) and the legacy v1 byte-per-ID bitmap format
// (returning reached and nil hits). Returns (nil, nil) if no valid header sentinel
// is present or if the poison byte indicates a partial write failure, causing
// the runner to fail safe and execute all mutant subprocesses without skipping.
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
	if len(data) < BaselineMagicSize || data[0] != baselineMagicV2 || data[1] != 'M' || data[2] != 'U' || data[3] != 'T' {
		return nil, nil
	}
	if len(data) > BaselinePoisonOffset && data[BaselinePoisonOffset] != 0 {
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
		if slot[baselineSlotByteReached] == 0 {
			continue
		}
		hit := BaselineHit{
			Reached:     true,
			BoundaryHit: slotFlag(slot, baselineSlotByteBoundary),
			SawLT:       slotFlag(slot, baselineSlotByteLT),
			SawGT:       slotFlag(slot, baselineSlotByteGT),
			VaryLHS:     slotFlag(slot, baselineSlotByteVaryLHS),
			VaryRHS:     slotFlag(slot, baselineSlotByteVaryRHS),
			CallBound:   readCallBound(slot),
			LTA:         readSlotString(slot, BaselineSampleOffset),
			LTB:         readSlotString(slot, BaselineSampleOffset+29),
			GTA:         readSlotString(slot, BaselineSampleOffset+58),
			GTB:         readSlotString(slot, BaselineSampleOffset+87),
		}
		reached[id] = true
		hits[id] = hit
	}
	return reached, hits
}

func slotFlag(slot []byte, idx int) bool {
	return idx < len(slot) && slot[idx] != 0
}

func readCallBound(slot []byte) uint64 {
	var bound uint64 = 2
	limit := min(len(slot), BaselineCallExpOffset+BaselineCallExpCount)
	for pos := BaselineCallExpOffset; pos < limit; pos++ {
		if slot[pos] != 0 {
			exp := pos - BaselineCallExpOffset
			bound = uint64(1) << (exp + 1)
		}
	}
	return bound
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
