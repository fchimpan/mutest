package engine

import (
	"go/token"
	"strings"
	"testing"

	"github.com/fchimpan/mutest/mutator"
)

func makeV2Header() []byte {
	return []byte{baselineMagicV2, 'M', 'U', 'T', 0, 0, 0, 0}
}

func putTestSlotStr(slot []byte, pos int, s string) {
	slot[pos] = byte(len(s))
	copy(slot[pos+1:], s)
}

func TestParseBaselineHits(t *testing.T) {
	t.Run("empty_and_invalid_headers", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			data []byte
		}{
			{"nil", nil},
			{"empty", []byte{}},
			{"unknown_magic_0", []byte{0, 1, 1}},
			{"unknown_magic_3", []byte{3, 'M', 'U', 'T', 0, 0, 0, 0}},
			{"short_v2_header_7_bytes", []byte{2, 'M', 'U', 'T', 0, 0, 0}},
			{"bad_v2_tag_M", []byte{2, 'X', 'U', 'T', 0, 0, 0, 0}},
			{"bad_v2_tag_U", []byte{2, 'M', 'X', 'T', 0, 0, 0, 0}},
			{"bad_v2_tag_T", []byte{2, 'M', 'U', 'X', 0, 0, 0, 0}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				reached, hits := ParseBaselineHits(tc.data)
				if reached != nil || hits != nil {
					t.Fatalf("expected (nil, nil), got (%v, %v)", reached, hits)
				}
			})
		}
	})

	t.Run("v1_legacy_bitmap", func(t *testing.T) {
		reached, hits := ParseBaselineHits([]byte{1, 1, 0, 2})
		if hits != nil {
			t.Fatalf("v1 format must return nil hits map, got %v", hits)
		}
		if reached == nil || !reached[1] || reached[2] || !reached[3] || len(reached) != 2 {
			t.Fatalf("unexpected v1 reached map: %v", reached)
		}
	})

	t.Run("v2_exact_header_only_means_zero_reached", func(t *testing.T) {
		reached, hits := ParseBaselineHits(makeV2Header())
		if reached == nil || hits == nil {
			t.Fatalf("v2 header must return non-nil empty maps, got (%v, %v)", reached, hits)
		}
		if len(reached) != 0 || len(hits) != 0 {
			t.Fatalf("expected empty maps, got (%v, %v)", reached, hits)
		}
	})

	t.Run("v2_slots_full_and_partial_trailing_one_byte", func(t *testing.T) {
		buf := make([]byte, BaselineHeaderSize+2*BaselineSlotSize+1)
		copy(buf, makeV2Header())

		// Slot 1: full 128-byte record with all sample strings at exact max (28 bytes) and normal lengths.
		s1 := buf[BaselineHeaderSize : BaselineHeaderSize+BaselineSlotSize]
		s1[0] = baselineFlagReached | baselineFlagLT | baselineFlagGT | baselineFlagVaryLHS | baselineFlagVaryRHS
		maxStr := strings.Repeat("x", BaselineMaxSampleLen)
		putTestSlotStr(s1, 1, maxStr)
		putTestSlotStr(s1, 30, "18")
		putTestSlotStr(s1, 59, "25")
		putTestSlotStr(s1, 88, "30")

		// Slot 2: zero flags (unreached, must be skipped).

		// Slot 3: 1-byte trailing write from _mutest_set_flags (exact boundary off == len(data)-1).
		buf[BaselineHeaderSize+2*BaselineSlotSize] = baselineFlagReached | baselineFlagBoundary

		reached, hits := ParseBaselineHits(buf)
		if !reached[1] || reached[2] || !reached[3] {
			t.Fatalf("unexpected reached map: %v", reached)
		}
		h1, ok := hits[1]
		if !ok || !h1.Reached || h1.BoundaryHit || !h1.SawLT || !h1.SawGT || !h1.VaryLHS || !h1.VaryRHS {
			t.Fatalf("unexpected slot 1 flags: %+v", h1)
		}
		if h1.LTA != maxStr || h1.LTB != "18" || h1.GTA != "25" || h1.GTB != "30" {
			t.Fatalf("unexpected slot 1 samples: %+v", h1)
		}

		if _, exists := hits[2]; exists {
			t.Fatalf("zero-flag slot 2 should be absent, got %+v", hits[2])
		}

		h3, ok := hits[3]
		if !ok || !h3.Reached || !h3.BoundaryHit || h3.LTA != "" || h3.LTB != "" {
			t.Fatalf("unexpected trailing 1-byte slot 3: %+v", h3)
		}
	})
}

func TestReadSlotStringBoundaries(t *testing.T) {
	// pos >= len(slot)
	if got := readSlotString([]byte{1}, 1); got != "" {
		t.Errorf("pos == len(slot): got %q, want empty", got)
	}
	if got := readSlotString([]byte{1}, 2); got != "" {
		t.Errorf("pos > len(slot): got %q, want empty", got)
	}
	// n == 0
	if got := readSlotString([]byte{0, 'a'}, 0); got != "" {
		t.Errorf("n == 0: got %q, want empty", got)
	}
	// n == 1, exact fit pos+1+n == len(slot)
	if got := readSlotString([]byte{1, 'a'}, 0); got != "a" {
		t.Errorf("exact fit n=1: got %q, want 'a'", got)
	}
	// truncated buffer: pos+1+n == len(slot)+1
	if got := readSlotString([]byte{2, 'a'}, 0); got != "" {
		t.Errorf("truncated buffer: got %q, want empty", got)
	}
	// n == BaselineMaxSampleLen (28): allowed
	exactMax := append([]byte{byte(BaselineMaxSampleLen)}, []byte(strings.Repeat("z", BaselineMaxSampleLen))...)
	if got := readSlotString(exactMax, 0); len(got) != BaselineMaxSampleLen {
		t.Errorf("n == 28: got len %d, want %d", len(got), BaselineMaxSampleLen)
	}
	// n == BaselineMaxSampleLen + 1 (29): rejected
	overMax := append([]byte{byte(BaselineMaxSampleLen + 1)}, []byte(strings.Repeat("z", BaselineMaxSampleLen+1))...)
	if got := readSlotString(overMax, 0); got != "" {
		t.Errorf("n == 29: got %q, want empty", got)
	}
}

func TestInstrumentFile_PopulatesOperandExprs(t *testing.T) {
	src := []byte(`package p

func Check(age int) bool {
	return age >= 18
}
`)
	points := []mutator.MutationPoint{
		{
			File:     "p.go",
			Package:  "p",
			NodeID:   0,
			Original: token.GEQ,
			Mutated:  token.GTR,
			MutestID: 1,
			Desc:     ">= to >",
		},
	}
	if _, _, err := instrumentFile(src, "p.go", points); err != nil {
		t.Fatalf("instrumentFile: %v", err)
	}
	if points[0].LHSExpr != "age" || points[0].RHSExpr != "18" {
		t.Fatalf("expected LHSExpr='age' RHSExpr='18', got LHS=%q RHS=%q", points[0].LHSExpr, points[0].RHSExpr)
	}
}
