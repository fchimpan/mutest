package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fchimpan/mutest/internal/process"
	"github.com/fchimpan/mutest/mutator"
)

// InstrumentedPackage represents a package with all mutations embedded
// in a single instrumented build.
type InstrumentedPackage struct {
	ImportPath       string
	BinaryPath       string
	Dir              string // absolute package source directory; used as the test binary's cwd
	Mutations        []mutator.MutationPoint
	NoTests          bool                // true when the package has no test files (no binary is built)
	Reached          map[int]bool        // 1-based MutestIDs reached during VerifyBaseline; nil if not recorded
	Baseline         map[int]BaselineHit // rich per-ID runtime telemetry from VerifyBaseline; nil if unavailable
	BaselineDuration time.Duration       // wall-clock duration of VerifyBaseline for this package
	TempDir          string
	OverlayPath      string
}

// helperSpec describes a generated _mutest_cmp_N helper function.
type helperSpec struct {
	ID       int
	Original token.Token
	Mutated  token.Token
}

// replacement describes a byte-range replacement in source code.
type replacement struct {
	start int
	end   int
	text  string
}

// InstrumentAll instruments all mutation points grouped by package.
// It assigns MutestIDs directly into the points slice and returns
// instrumented packages ready for a single build each.
func (e *Engine) InstrumentAll(points []mutator.MutationPoint) (map[string]*InstrumentedPackage, error) {
	// Group by import path, keeping original indices for direct ID assignment.
	byPkg := make(map[string][]int) // importPath → indices into points
	for i := range points {
		byPkg[points[i].ImportPath] = append(byPkg[points[i].ImportPath], i)
	}

	result := make(map[string]*InstrumentedPackage, len(byPkg))

	importPaths := make([]string, 0, len(byPkg))
	for importPath := range byPkg {
		importPaths = append(importPaths, importPath)
	}
	sort.Strings(importPaths)
	for _, importPath := range importPaths {
		indices := byPkg[importPath]
		// Assign MutestIDs (1-based) directly into the original slice.
		pkgPoints := make([]mutator.MutationPoint, len(indices))
		for rank, idx := range indices {
			points[idx].MutestID = rank + 1
			pkgPoints[rank] = points[idx]
		}

		pkg, err := e.instrumentPackage(importPath, pkgPoints)
		if err != nil {
			CleanupInstrumented(result)
			return nil, fmt.Errorf("instrument %s: %w", importPath, err)
		}
		for rank, idx := range indices {
			points[idx] = pkg.Mutations[rank]
		}
		result[importPath] = pkg
	}

	return result, nil
}

// instrumentPackage instruments a single package with all its mutations.
func (e *Engine) instrumentPackage(importPath string, points []mutator.MutationPoint) (_ *InstrumentedPackage, retErr error) {
	// Group point indices by file so operand metadata populated during AST
	// instrumentation flows back into points (and pkg.Mutations).
	byFileIdx := make(map[string][]int)
	for i, p := range points {
		byFileIdx[p.File] = append(byFileIdx[p.File], i)
	}

	tempDir, err := os.MkdirTemp("", "mutest-inst-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			os.RemoveAll(tempDir)
		}
	}()

	overlayReplace := make(map[string]string)
	var allHelpers []helperSpec
	fileIdx := 0

	filePaths := make([]string, 0, len(byFileIdx))
	for fp := range byFileIdx {
		filePaths = append(filePaths, fp)
	}
	sort.Strings(filePaths)

	for _, filePath := range filePaths {
		idxs := byFileIdx[filePath]
		filePoints := make([]mutator.MutationPoint, len(idxs))
		for i, origIdx := range idxs {
			filePoints[i] = points[origIdx]
		}
		src := e.sourceCache[filePath]
		if src == nil {
			return nil, fmt.Errorf("source not cached for %s", filePath)
		}

		instrumented, helpers, err := instrumentFile(src, filePath, filePoints)
		if err != nil {
			return nil, fmt.Errorf("instrument %s: %w", filePath, err)
		}
		for i, origIdx := range idxs {
			points[origIdx] = filePoints[i]
		}

		// Use sequential filenames to avoid filepath.Base collisions.
		outPath := filepath.Join(tempDir, fmt.Sprintf("file%d.go", fileIdx))
		fileIdx++
		if err := os.WriteFile(outPath, instrumented, 0644); err != nil {
			return nil, err
		}
		overlayReplace[filePath] = outPath
		allHelpers = append(allHelpers, helpers...)
	}

	// Write mutest_runtime.go to temp dir and add to overlay.
	pkgName := points[0].Package
	pkgDir := filepath.Dir(points[0].File)
	runtimeVirtualPath := filepath.Join(pkgDir, "mutest_runtime.go")
	// A real file at this exact path would otherwise be silently replaced by
	// the overlay (its declarations vanish from the build with no warning,
	// surfacing as a baffling "undefined" error). Fail loudly instead of
	// picking a random overlay name, which would break overlay reproducibility.
	if _, err := os.Stat(runtimeVirtualPath); err == nil {
		return nil, fmt.Errorf("cannot instrument %s: a file named mutest_runtime.go already exists; please rename it", importPath)
	}
	runtimeSrc := generateRuntimeForPackage(pkgName, importPath, allHelpers, len(points))
	runtimeTempPath := filepath.Join(tempDir, "mutest_runtime.go")
	if err := os.WriteFile(runtimeTempPath, runtimeSrc, 0644); err != nil {
		return nil, err
	}
	overlayReplace[runtimeVirtualPath] = runtimeTempPath

	// Write overlay JSON.
	overlayData, err := json.Marshal(Overlay{Replace: overlayReplace})
	if err != nil {
		return nil, err
	}
	overlayPath := filepath.Join(tempDir, "overlay.json")
	if err := os.WriteFile(overlayPath, overlayData, 0644); err != nil {
		return nil, err
	}

	return &InstrumentedPackage{
		ImportPath:  importPath,
		Dir:         pkgDir, // absolute (points[0].File is absolute); used as the test binary's cwd
		Mutations:   points,
		TempDir:     tempDir,
		OverlayPath: overlayPath,
	}, nil
}

// nodeKey uniquely identifies a mutation point in the AST walk.
// NodeID alone is insufficient because different mutators maintain
// independent counters during Discover.
type nodeKey struct {
	nodeID int
	op     token.Token // Original operator disambiguates between mutators
}

// mutTarget holds the raw position and mutation info collected during the AST walk.
// The replacement text is built later in a bottom-up pass so that nested mutations
// can be embedded into outer replacement text.
type mutTarget struct {
	xStart, xEnd int // byte offsets in original source for LHS operand
	yStart, yEnd int // byte offsets in original source for RHS operand
	point        mutator.MutationPoint
}

// fullStart/fullEnd returns the byte range of the entire binary expression.
func (t *mutTarget) fullStart() int { return t.xStart }
func (t *mutTarget) fullEnd() int   { return t.yEnd }

// isInclusiveOrdered reports whether tok is an ordered comparison that
// evaluates to true when its operands are equal (>= or <=).
func isInclusiveOrdered(tok token.Token) bool {
	switch tok {
	case token.GEQ, token.LEQ:
		return true
	default:
		return false
	}
}

// instrumentFile replaces mutation target expressions with instrumented forms.
// Nested binary expressions (e.g., `(a > b) == flag`) are handled by building
// replacement text bottom-up: inner replacements are embedded in outer ones.
func instrumentFile(src []byte, filePath string, points []mutator.MutationPoint) ([]byte, []helperSpec, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filePath, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}

	// Build a map keyed on (NodeID, Original) to handle multiple mutators
	// that assign the same NodeID independently.
	pointIdxByKey := make(map[nodeKey]int, len(points))
	for i, p := range points {
		pointIdxByKey[nodeKey{p.NodeID, p.Original}] = i
	}

	// Phase 1: Collect all mutation targets with their byte positions.
	var targets []mutTarget
	nodeID := 0

	ast.Inspect(file, func(n ast.Node) bool {
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}

		key := nodeKey{nodeID, bin.Op}
		if idx, exists := pointIdxByKey[key]; exists {
			xStart := fset.Position(bin.X.Pos()).Offset
			xEnd := fset.Position(bin.X.End()).Offset
			yStart := fset.Position(bin.Y.Pos()).Offset
			yEnd := fset.Position(bin.Y.End()).Offset
			points[idx].LHSExpr = strings.TrimSpace(string(src[xStart:xEnd]))
			points[idx].RHSExpr = strings.TrimSpace(string(src[yStart:yEnd]))
			targets = append(targets, mutTarget{
				xStart: xStart,
				xEnd:   xEnd,
				yStart: yStart,
				yEnd:   yEnd,
				point:  points[idx],
			})
		}

		nodeID++
		return true
	})

	// A point that matched no AST node would be scheduled by the runner as a
	// no-op mutant and silently reported SURVIVED; fail loudly instead.
	if len(targets) != len(points) {
		return nil, nil, fmt.Errorf("only %d of %d mutation points matched an AST node", len(targets), len(points))
	}

	// Phase 2: Build replacement text bottom-up (innermost first).
	// Sort by range size ascending so inner targets are processed first.
	sort.Slice(targets, func(i, j int) bool {
		ri := targets[i].fullEnd() - targets[i].fullStart()
		rj := targets[j].fullEnd() - targets[j].fullStart()
		return ri < rj
	})

	// Store completed replacements keyed by their range in the original source.
	builtRepls := make(map[[2]int]replacement)

	var helpers []helperSpec

	for i := range targets {
		t := &targets[i]
		pt := t.point

		// Extract LHS/RHS text, applying any already-built inner replacements.
		lhs := textWithInnerRepls(src, t.xStart, t.xEnd, builtRepls)
		rhs := textWithInnerRepls(src, t.yStart, t.yEnd, builtRepls)

		var callExpr string
		if pt.Original == token.EQL || pt.Original == token.NEQ {
			// Equality operands may legally have different static types
			// (e.g. `any == error`), which a one-type-parameter generic
			// helper cannot infer, and moving them into a helper or closure
			// would change meaning: `any`-boxing makes named-vs-unnamed
			// concrete types compare unequal, and recover() stops a panic
			// only when called directly by a deferred function. Evaluating
			// the comparison directly as the bool argument to _mutest_eq
			// keeps the operands verbatim in place (and recover() in the
			// deferred frame) while letting the runtime observe the
			// original outcome for flip attribution. Comparing against
			// `(0 == 1)` yields an untyped bool so defined-bool-type
			// contexts keep compiling.
			callExpr = fmt.Sprintf("(_mutest_eq(%d, %s %s %s) != (0 == 1))", pt.MutestID, lhs, pt.Original.String(), rhs)
		} else if pt.Constant {
			// Keep arbitrary-precision constant operands in their original context
			// while still recording whether the constant boundary LHS == RHS holds.
			origEq := 0
			if isInclusiveOrdered(pt.Original) {
				origEq = 1
			}
			callExpr = fmt.Sprintf("((%s %s %s) != _mutest_on_const(%d, (%s) == (%s), %d))", lhs, pt.Original.String(), rhs, pt.MutestID, lhs, rhs, origEq)
		} else {
			// Ordered mutations are not negations (`>` vs `>=`), so they go
			// through a generic helper instead. Compare against `(0 == 1)` rather
			// than the predeclared identifier `false` so a local variable named
			// `false` cannot shadow it, while still yielding an untyped bool.
			callExpr = fmt.Sprintf("(_mutest_cmp_%d(%s, %s) != (0 == 1))", pt.MutestID, lhs, rhs)
			helpers = append(helpers, helperSpec{ID: pt.MutestID, Original: pt.Original, Mutated: pt.Mutated})
		}

		builtRepls[[2]int{t.fullStart(), t.fullEnd()}] = replacement{
			start: t.fullStart(),
			end:   t.fullEnd(),
			text:  callExpr,
		}
	}

	// Phase 3: Apply only root replacements (those not contained in any other).
	var rootRepls []replacement
	for key, r := range builtRepls {
		nested := false
		for outerKey := range builtRepls {
			if key != outerKey && key[0] >= outerKey[0] && key[1] <= outerKey[1] {
				nested = true
				break
			}
		}
		if !nested {
			rootRepls = append(rootRepls, r)
		}
	}

	sort.Slice(rootRepls, func(i, j int) bool {
		return rootRepls[i].start > rootRepls[j].start
	})

	var buf bytes.Buffer
	buf.Grow(len(src) * 2)
	pos := 0
	for _, r := range slices.Backward(rootRepls) {
		buf.Write(src[pos:r.start])
		buf.WriteString(r.text)
		pos = r.end
	}
	buf.Write(src[pos:])

	return buf.Bytes(), helpers, nil
}

// textWithInnerRepls extracts text from src[start:end], applying any
// already-built inner replacements that fall within that range.
// Only "root" replacements are applied — those not nested inside another
// replacement within the same range — since nested ones are already
// embedded in their parent's text.
func textWithInnerRepls(src []byte, start, end int, built map[[2]int]replacement) string {
	// Collect replacements within [start, end) that are not contained
	// in another replacement also within [start, end).
	var roots []replacement
	for key, r := range built {
		if key[0] < start || key[1] > end {
			continue
		}
		nested := false
		for outerKey := range built {
			if key == outerKey {
				continue
			}
			if outerKey[0] < start || outerKey[1] > end {
				continue
			}
			if key[0] >= outerKey[0] && key[1] <= outerKey[1] {
				nested = true
				break
			}
		}
		if !nested {
			roots = append(roots, r)
		}
	}
	if len(roots) == 0 {
		return string(src[start:end])
	}

	sort.Slice(roots, func(i, j int) bool {
		return roots[i].start < roots[j].start
	})

	var buf strings.Builder
	pos := start
	for _, r := range roots {
		buf.Write(src[pos:r.start])
		buf.WriteString(r.text)
		pos = r.end
	}
	buf.Write(src[pos:end])
	return buf.String()
}

// generateRuntime generates the mutest_runtime.go file content without package-scoping guards.
func generateRuntime(pkg string, helpers []helperSpec, maxIDs ...int) []byte {
	maxID := 0
	if len(maxIDs) > 0 {
		maxID = maxIDs[0]
	}
	return generateRuntimeForPackage(pkg, "", helpers, maxID)
}

// generateRuntimeForPackage generates the mutest_runtime.go file content scoped
// to importPath so child processes executing unrelated instrumented binaries
// neither corrupt baseline.hits nor accidentally activate foreign MUTEST_IDs,
// while same-binary TestHelperProcess (os.Args[0]) subprocesses merge cleanly.
func generateRuntimeForPackage(pkg, importPath string, helpers []helperSpec, maxID int) []byte {
	for _, h := range helpers {
		maxID = max(maxID, h.ID)
	}

	var b strings.Builder

	b.WriteString("package " + pkg + "\n\n")

	b.WriteString("import (\n")
	b.WriteString("\t_mutest_os \"os\"\n")
	if len(helpers) > 0 {
		b.WriteString("\t_mutest_reflect \"reflect\"\n")
	}
	b.WriteString("\t_mutest_runtime \"runtime\"\n")
	b.WriteString("\t_mutest_strconv \"strconv\"\n")
	b.WriteString("\t_mutest_sync \"sync\"\n")
	b.WriteString("\t_mutest_atomic \"sync/atomic\"\n")
	b.WriteString("\t_mutest_time \"time\"\n")
	b.WriteString(")\n\n")

	b.WriteString("const (\n")
	b.WriteString("\t_mutest_f_reached  uint32 = 1 << 0\n")
	b.WriteString("\t_mutest_f_boundary uint32 = 1 << 1\n")
	b.WriteString("\t_mutest_f_lt       uint32 = 1 << 2\n")
	b.WriteString("\t_mutest_f_gt       uint32 = 1 << 3\n")
	b.WriteString("\t_mutest_f_vary_lhs uint32 = 1 << 4\n")
	b.WriteString("\t_mutest_f_vary_rhs uint32 = 1 << 5\n")
	b.WriteString("\t_mutest_max_writes uint32 = 8\n")
	b.WriteString(")\n\n")

	// Use sync.Once to ensure _mutest_active is initialized before first use,
	// regardless of init() execution order across files, and also run
	// _mutest_init() in package init() so MUTEST_ID is latched before TestMain
	// or any test can clear environment variables (e.g. os.Clearenv()).
	b.WriteString("var (\n")
	b.WriteString("\t_mutest_active         int\n")
	b.WriteString("\t_mutest_hit_path       string\n")
	b.WriteString("\t_mutest_hit_file       *_mutest_os.File\n")
	b.WriteString("\t_mutest_poisoned       _mutest_atomic.Bool\n")
	fmt.Fprintf(&b, "\t_mutest_flags          [%d]_mutest_atomic.Uint32\n", maxID+1)
	fmt.Fprintf(&b, "\t_mutest_base_calls     [%d]_mutest_atomic.Uint64\n", maxID+1)
	b.WriteString("\t_mutest_loop_bound     uint64\n")
	b.WriteString("\t_mutest_pkg_loop_bound uint64\n")
	b.WriteString("\t_mutest_loop_file      string\n")
	b.WriteString("\t_mutest_loop_calls     _mutest_atomic.Uint64\n")
	b.WriteString("\t_mutest_loop_start     _mutest_atomic.Int64\n")
	b.WriteString("\t_mutest_pkg_calls      _mutest_atomic.Uint64\n")
	b.WriteString("\t_mutest_pkg_start      _mutest_atomic.Int64\n")
	b.WriteString("\t_mutest_flip_file      string\n")
	b.WriteString("\t_mutest_flip_calls     _mutest_atomic.Uint64\n")
	b.WriteString("\t_mutest_flip_count     _mutest_atomic.Uint32\n")
	b.WriteString("\t_mutest_flip_mu        _mutest_sync.Mutex\n")
	b.WriteString("\t_mutest_flip_seen      map[string]bool\n")
	b.WriteString("\t_mutest_once           _mutest_sync.Once\n")
	b.WriteString(")\n\n")
	b.WriteString("func init() {\n")
	b.WriteString("\t_mutest_init()\n")
	b.WriteString("}\n\n")
	b.WriteString("func _mutest_pkg_ok(envKey string) bool {\n")
	if importPath == "" {
		b.WriteString("\t_ = envKey\n\treturn true\n")
	} else {
		fmt.Fprintf(&b, "\tv := _mutest_os.Getenv(envKey)\n\treturn v == \"\" || v == %q\n", importPath)
	}
	b.WriteString("}\n\n")
	b.WriteString("func _mutest_init() {\n")
	b.WriteString("\t_mutest_once.Do(func() {\n")
		b.WriteString("\t\tif s := _mutest_os.Getenv(\"MUTEST_ID\"); s != \"\" && _mutest_pkg_ok(\"MUTEST_PKG\") {\n")
		b.WriteString("\t\t\t_mutest_active, _ = _mutest_strconv.Atoi(s)\n")
		b.WriteString("\t\t\tif lb := _mutest_os.Getenv(\"MUTEST_LOOP_BOUND\"); lb != \"\" {\n")
		b.WriteString("\t\t\t\t_mutest_loop_bound, _ = _mutest_strconv.ParseUint(lb, 10, 64)\n")
		b.WriteString("\t\t\t}\n")
		b.WriteString("\t\t\tif plb := _mutest_os.Getenv(\"MUTEST_PKG_LOOP_BOUND\"); plb != \"\" {\n")
		b.WriteString("\t\t\t\t_mutest_pkg_loop_bound, _ = _mutest_strconv.ParseUint(plb, 10, 64)\n")
		b.WriteString("\t\t\t}\n")
		b.WriteString("\t\t\t_mutest_loop_file = _mutest_os.Getenv(\"MUTEST_LOOP_FILE\")\n")
		b.WriteString("\t\t\t_mutest_flip_file = _mutest_os.Getenv(\"MUTEST_FLIP_FILE\")\n")
		b.WriteString("\t\t}\n")
	b.WriteString("\t\tif p := _mutest_os.Getenv(\"MUTEST_HIT_FILE\"); p != \"\" && _mutest_pkg_ok(\"MUTEST_HIT_PKG\") {\n")
	b.WriteString("\t\t\tif f, err := _mutest_os.OpenFile(p, _mutest_os.O_WRONLY|_mutest_os.O_CREATE, 0600); err == nil {\n")
	b.WriteString("\t\t\t\tvar hdr [4]byte = [4]byte{2, 'M', 'U', 'T'}\n")
	b.WriteString("\t\t\t\tif n, werr := f.WriteAt(hdr[:], 0); werr == nil && n == 4 {\n")
	b.WriteString("\t\t\t\t\t_mutest_hit_path = p\n")
	b.WriteString("\t\t\t\t\t_mutest_hit_file = f\n")
	b.WriteString("\t\t\t\t} else {\n")
	b.WriteString("\t\t\t\t\t_ = f.Close()\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t})\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_write_at(buf []byte, off int64) {\n")
	b.WriteString("\tif _mutest_hit_file == nil || _mutest_poisoned.Load() {\n")
	b.WriteString("\t\treturn\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif n, err := _mutest_hit_file.WriteAt(buf, off); err != nil || n != len(buf) {\n")
	b.WriteString("\t\tif _mutest_poisoned.CompareAndSwap(false, true) {\n")
	b.WriteString("\t\t\tvar p [1]byte = [1]byte{1}\n")
	b.WriteString("\t\t\tif _, perr := _mutest_hit_file.WriteAt(p[:], 4); perr != nil && _mutest_hit_path != \"\" {\n")
	b.WriteString("\t\t\t\tif f, oerr := _mutest_os.OpenFile(_mutest_hit_path, _mutest_os.O_WRONLY, 0600); oerr == nil {\n")
	b.WriteString("\t\t\t\t\t_, _ = f.WriteAt(p[:], 4)\n")
	b.WriteString("\t\t\t\t\t_ = f.Close()\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_record_call(id int) {\n")
	b.WriteString("\tif _mutest_hit_file != nil && id > 0 && id < len(_mutest_base_calls) {\n")
	b.WriteString("\t\tc := _mutest_base_calls[id].Add(1)\n")
	b.WriteString("\t\tif c&(c-1) == 0 {\n")
	b.WriteString("\t\t\tk := 0\n")
	b.WriteString("\t\t\tfor v := c; v > 1; v >>= 1 {\n")
	b.WriteString("\t\t\t\tk++\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tif k >= 50 {\n")
	b.WriteString("\t\t\t\tk = 49\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tvar one [1]byte = [1]byte{1}\n")
	b.WriteString("\t\t\t_mutest_write_at(one[:], int64(8+(id-1)*192+128+k))\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_abort_loop() {\n")
	b.WriteString("\tif _mutest_loop_file != \"\" {\n")
	b.WriteString("\t\t_ = _mutest_os.WriteFile(_mutest_loop_file, []byte{1}, 0600)\n")
	b.WriteString("\t}\n")
	b.WriteString("\t_mutest_os.Exit(86)\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_check_loop(id int) {\n")
	b.WriteString("\tif _mutest_active == id && _mutest_loop_bound > 0 {\n")
	b.WriteString("\t\tc := _mutest_loop_calls.Add(1)\n")
	b.WriteString("\t\tif c&511 == 0 {\n")
	b.WriteString("\t\t\tb := _mutest_loop_bound\n")
	b.WriteString("\t\t\tif b > 1<<50 {\n")
	b.WriteString("\t\t\t\tb = 1 << 50\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tminCalls := b * 32\n")
	b.WriteString("\t\t\tif minCalls < 512 {\n")
	b.WriteString("\t\t\t\tminCalls = 512\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tif c >= minCalls {\n")
	b.WriteString("\t\t\t\tnow := _mutest_time.Now().UnixNano()\n")
	b.WriteString("\t\t\t\tstart := _mutest_loop_start.Load()\n")
	b.WriteString("\t\t\t\tif start == 0 {\n")
	b.WriteString("\t\t\t\t\t_mutest_loop_start.CompareAndSwap(0, now)\n")
	b.WriteString("\t\t\t\t} else {\n")
	b.WriteString("\t\t\t\t\telapsed := now - start\n")
	b.WriteString("\t\t\t\t\ttier1 := b * 256\n")
	b.WriteString("\t\t\t\t\tif tier1 < 262144 {\n")
	b.WriteString("\t\t\t\t\t\ttier1 = 262144\n")
	b.WriteString("\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t\ttier2 := b * 64\n")
	b.WriteString("\t\t\t\t\tif tier2 < 8192 {\n")
	b.WriteString("\t\t\t\t\t\ttier2 = 8192\n")
	b.WriteString("\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t\tif (c >= tier1 && elapsed >= 25000000) || (c >= tier2 && elapsed >= 80000000) || elapsed >= 200000000 {\n")
	b.WriteString("\t\t\t\t\t\t_mutest_abort_loop()\n")
	b.WriteString("\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif _mutest_pkg_loop_bound > 0 {\n")
	b.WriteString("\t\tpc := _mutest_pkg_calls.Add(1)\n")
	b.WriteString("\t\tif pc&2047 == 0 {\n")
	b.WriteString("\t\t\tpb := _mutest_pkg_loop_bound\n")
	b.WriteString("\t\t\tif pb > 1<<50 {\n")
	b.WriteString("\t\t\t\tpb = 1 << 50\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tminPkg := pb * 64\n")
	b.WriteString("\t\t\tif minPkg < 262144 {\n")
	b.WriteString("\t\t\t\tminPkg = 262144\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tif pc >= minPkg {\n")
	b.WriteString("\t\t\t\tnow := _mutest_time.Now().UnixNano()\n")
	b.WriteString("\t\t\t\tstart := _mutest_pkg_start.Load()\n")
	b.WriteString("\t\t\t\tif start == 0 {\n")
	b.WriteString("\t\t\t\t\t_mutest_pkg_start.CompareAndSwap(0, now)\n")
	b.WriteString("\t\t\t\t} else if now-start >= 80000000 {\n")
	b.WriteString("\t\t\t\t\t_mutest_abort_loop()\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_mark_bits(id int, bits uint32) {\n")
	b.WriteString("\tif _mutest_hit_file != nil && id > 0 && id < len(_mutest_flags) {\n")
	b.WriteString("\t\tfor {\n")
	b.WriteString("\t\t\told := _mutest_flags[id].Load()\n")
	b.WriteString("\t\t\tnext := old | bits\n")
	b.WriteString("\t\t\tif next == old {\n")
	b.WriteString("\t\t\t\treturn\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tif _mutest_flags[id].CompareAndSwap(old, next) {\n")
	b.WriteString("\t\t\t\tadded := next &^ old\n")
	b.WriteString("\t\t\t\tbase := int64(8 + (id-1)*192)\n")
	b.WriteString("\t\t\t\tvar one [1]byte = [1]byte{1}\n")
	b.WriteString("\t\t\t\tfor bit := uint32(0); bit < 6; bit++ {\n")
	b.WriteString("\t\t\t\t\tif added&(1<<bit) != 0 {\n")
	b.WriteString("\t\t\t\t\t\t_mutest_write_at(one[:], base+int64(bit))\n")
	b.WriteString("\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t\treturn\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_record_hit(id int) {\n")
	b.WriteString("\tif _mutest_hit_file != nil {\n")
	b.WriteString("\t\t_mutest_record_call(id)\n")
	b.WriteString("\t\t_mutest_mark_bits(id, _mutest_f_reached)\n")
	b.WriteString("\t} else if _mutest_active != 0 {\n")
	b.WriteString("\t\t_mutest_check_loop(id)\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_is_test_sym(sym string) bool {\n")
	b.WriteString("\tfor _, prefix := range []string{\"Test\", \"Benchmark\", \"Fuzz\", \"Example\"} {\n")
	b.WriteString("\t\tif len(sym) >= len(prefix) && sym[:len(prefix)] == prefix {\n")
	b.WriteString("\t\t\tif len(sym) == len(prefix) {\n")
	b.WriteString("\t\t\t\treturn true\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tc := sym[len(prefix)]\n")
	b.WriteString("\t\t\tif c < 'a' || c > 'z' {\n")
	b.WriteString("\t\t\t\treturn true\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn false\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_caller_test() (string, string, int) {\n")
	b.WriteString("\tvar pcs [32]uintptr\n")
	b.WriteString("\tn := _mutest_runtime.Callers(3, pcs[:])\n")
	b.WriteString("\tif n == 0 {\n")
	b.WriteString("\t\treturn \"\", \"\", 0\n")
	b.WriteString("\t}\n")
	b.WriteString("\tframes := _mutest_runtime.CallersFrames(pcs[:n])\n")
	b.WriteString("\tfor {\n")
	b.WriteString("\t\tf, more := frames.Next()\n")
	b.WriteString("\t\tif len(f.File) >= 8 && f.File[len(f.File)-8:] == \"_test.go\" {\n")
	b.WriteString("\t\t\tfn := f.Function\n")
	b.WriteString("\t\t\tif slash := len(fn) - 1; slash >= 0 {\n")
	b.WriteString("\t\t\t\tfor i := slash; i >= 0; i-- {\n")
	b.WriteString("\t\t\t\t\tif fn[i] == '/' {\n")
	b.WriteString("\t\t\t\t\t\tfn = fn[i+1:]\n")
	b.WriteString("\t\t\t\t\t\tbreak\n")
	b.WriteString("\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\tfor i := 0; i < len(fn); i++ {\n")
	b.WriteString("\t\t\t\tif fn[i] == '.' {\n")
	b.WriteString("\t\t\t\t\tsym := fn[i+1:]\n")
	b.WriteString("\t\t\t\t\tif _mutest_is_test_sym(sym) {\n")
	b.WriteString("\t\t\t\t\t\tfor j := 0; j < len(sym); j++ {\n")
	b.WriteString("\t\t\t\t\t\t\tif sym[j] == '.' {\n")
	b.WriteString("\t\t\t\t\t\t\t\tsym = sym[:j]\n")
	b.WriteString("\t\t\t\t\t\t\t\tbreak\n")
	b.WriteString("\t\t\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t\t\treturn sym, f.File, f.Line\n")
	b.WriteString("\t\t\t\t\t}\n")
	b.WriteString("\t\t\t\t\tbreak\n")
	b.WriteString("\t\t\t\t}\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t\tif !more {\n")
	b.WriteString("\t\t\tbreak\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn \"\", \"\", 0\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_record_flip_now(orig bool, val string) {\n")
	b.WriteString("\ttestName, file, line := _mutest_caller_test()\n")
	b.WriteString("\torigStr := \"0\"\n")
	b.WriteString("\tif orig {\n")
	b.WriteString("\t\torigStr = \"1\"\n")
	b.WriteString("\t}\n")
	b.WriteString("\tentry := testName + \"\\t\" + file + \"\\t\" + _mutest_strconv.Itoa(line) + \"\\t\" + origStr + \"\\t\" + val\n")
	b.WriteString("\t_mutest_flip_mu.Lock()\n")
	b.WriteString("\tdefer _mutest_flip_mu.Unlock()\n")
	b.WriteString("\tif len(_mutest_flip_seen) >= 8 || _mutest_flip_seen[entry] {\n")
	b.WriteString("\t\treturn\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif _mutest_flip_seen == nil {\n")
	b.WriteString("\t\t_mutest_flip_seen = make(map[string]bool, 8)\n")
	b.WriteString("\t}\n")
	b.WriteString("\t_mutest_flip_seen[entry] = true\n")
	b.WriteString("\t_mutest_flip_count.Store(uint32(len(_mutest_flip_seen)))\n")
	b.WriteString("\tif f, err := _mutest_os.OpenFile(_mutest_flip_file, _mutest_os.O_WRONLY|_mutest_os.O_CREATE|_mutest_os.O_APPEND, 0600); err == nil {\n")
	b.WriteString("\t\t_, _ = f.WriteString(entry + \"\\n\")\n")
	b.WriteString("\t\t_ = f.Close()\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_record_flip(orig bool) {\n")
	b.WriteString("\tif _mutest_flip_file == \"\" || _mutest_flip_count.Load() >= 8 {\n")
	b.WriteString("\t\treturn\n")
	b.WriteString("\t}\n")
	b.WriteString("\tc := _mutest_flip_calls.Add(1)\n")
	b.WriteString("\tif c > 16 && c&(c-1) != 0 {\n")
	b.WriteString("\t\treturn\n")
	b.WriteString("\t}\n")
	b.WriteString("\t_mutest_record_flip_now(orig, \"\")\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_eq(id int, orig bool) bool {\n")
	b.WriteString("\t_mutest_init()\n")
	b.WriteString("\t_mutest_record_hit(id)\n")
	b.WriteString("\tif _mutest_active == id {\n")
	b.WriteString("\t\t_mutest_record_flip(orig)\n")
	b.WriteString("\t\treturn !orig\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn orig\n")
	b.WriteString("}\n\n")

	b.WriteString("func _mutest_on_const(id int, eq bool, origEq int) bool {\n")
	b.WriteString("\t_mutest_init()\n")
	b.WriteString("\tif _mutest_hit_file != nil {\n")
	b.WriteString("\t\t_mutest_record_call(id)\n")
	b.WriteString("\t\tbits := _mutest_f_reached\n")
	b.WriteString("\t\tif eq {\n")
	b.WriteString("\t\t\tbits |= _mutest_f_boundary\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t\t_mutest_mark_bits(id, bits)\n")
	b.WriteString("\t} else if _mutest_active != 0 {\n")
	b.WriteString("\t\t_mutest_check_loop(id)\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif _mutest_active == id && eq {\n")
	b.WriteString("\t\t_mutest_record_flip(origEq != 0)\n")
	b.WriteString("\t\treturn true\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn false\n")
	b.WriteString("}\n")

	if len(helpers) > 0 {
		b.WriteString("\ntype _mutest_ordered interface { ~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64 | ~string }\n\n")
		b.WriteString("type _mutest_slot struct {\n")
		b.WriteString("\tmu       _mutest_sync.Mutex\n")
		b.WriteString("\thasFirst bool\n")
		b.WriteString("\tfirstA   interface{}\n")
		b.WriteString("\tfirstB   interface{}\n")
		b.WriteString("\thasLT    bool\n")
		b.WriteString("\tltA      interface{}\n")
		b.WriteString("\tltB      interface{}\n")
		b.WriteString("\tltAStr   string\n")
		b.WriteString("\tltBStr   string\n")
		b.WriteString("\thasGT    bool\n")
		b.WriteString("\tgtA      interface{}\n")
		b.WriteString("\tgtB      interface{}\n")
		b.WriteString("\tgtAStr   string\n")
		b.WriteString("\tgtBStr   string\n")
		b.WriteString("}\n\n")
		b.WriteString("var (\n")
		fmt.Fprintf(&b, "\t_mutest_writes [%d]_mutest_atomic.Uint32\n", maxID+1)
		fmt.Fprintf(&b, "\t_mutest_slots  [%d]_mutest_slot\n", maxID+1)
		b.WriteString(")\n\n")
		b.WriteString("func _mutest_format_str(s string) string {\n")
		b.WriteString("\tout := \"\\\"\"\n")
		b.WriteString("\tfor _, r := range s {\n")
		b.WriteString("\t\tq := _mutest_strconv.QuoteRune(r)\n")
		b.WriteString("\t\tinner := q[1 : len(q)-1]\n")
		b.WriteString("\t\tif inner == \"\\\"\" {\n")
		b.WriteString("\t\t\tinner = \"\\\\\\\"\"\n")
		b.WriteString("\t\t} else if inner == \"\\\\'\" {\n")
		b.WriteString("\t\t\tinner = \"'\"\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\tif len(out)+len(inner)+4 > 28 {\n")
		b.WriteString("\t\t\treturn out + \"\\\"...\"\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\tout += inner\n")
		b.WriteString("\t}\n")
		b.WriteString("\treturn out + \"\\\"\"\n")
		b.WriteString("}\n\n")
		b.WriteString("func _mutest_format_val(v interface{}) string {\n")
		b.WriteString("\trv := _mutest_reflect.ValueOf(v)\n")
		b.WriteString("\tswitch rv.Kind() {\n")
		b.WriteString("\tcase _mutest_reflect.Int, _mutest_reflect.Int8, _mutest_reflect.Int16, _mutest_reflect.Int32, _mutest_reflect.Int64:\n")
		b.WriteString("\t\treturn _mutest_strconv.FormatInt(rv.Int(), 10)\n")
		b.WriteString("\tcase _mutest_reflect.Uint, _mutest_reflect.Uint8, _mutest_reflect.Uint16, _mutest_reflect.Uint32, _mutest_reflect.Uint64, _mutest_reflect.Uintptr:\n")
		b.WriteString("\t\treturn _mutest_strconv.FormatUint(rv.Uint(), 10)\n")
		b.WriteString("\tcase _mutest_reflect.Float32:\n")
		b.WriteString("\t\treturn _mutest_strconv.FormatFloat(rv.Float(), 'g', -1, 32)\n")
		b.WriteString("\tcase _mutest_reflect.Float64:\n")
		b.WriteString("\t\treturn _mutest_strconv.FormatFloat(rv.Float(), 'g', -1, 64)\n")
		b.WriteString("\tcase _mutest_reflect.String:\n")
		b.WriteString("\t\treturn _mutest_format_str(rv.String())\n")
		b.WriteString("\tdefault:\n")
		b.WriteString("\t\treturn \"?\"\n")
		b.WriteString("\t}\n")
		b.WriteString("}\n\n")
		b.WriteString("func _mutest_put_str(dst []byte, pos int, v string) {\n")
		b.WriteString("\tn := len(v)\n")
		b.WriteString("\tif n > 28 {\n")
		b.WriteString("\t\tn = 28\n")
		b.WriteString("\t}\n")
		b.WriteString("\tdst[pos] = byte(n)\n")
		b.WriteString("\tfor i := 0; i < n; i++ {\n")
		b.WriteString("\t\tdst[pos+1+i] = v[i]\n")
		b.WriteString("\t}\n")
		b.WriteString("}\n\n")
		b.WriteString("func _mutest_flush_samples(id int, s *_mutest_slot) {\n")
		b.WriteString("\tvar buf [116]byte\n")
		b.WriteString("\t_mutest_put_str(buf[:], 0, s.ltAStr)\n")
		b.WriteString("\t_mutest_put_str(buf[:], 29, s.ltBStr)\n")
		b.WriteString("\t_mutest_put_str(buf[:], 58, s.gtAStr)\n")
		b.WriteString("\t_mutest_put_str(buf[:], 87, s.gtBStr)\n")
		b.WriteString("\t_mutest_write_at(buf[:], int64(8+(id-1)*192+8))\n")
		b.WriteString("}\n\n")
		b.WriteString("func _mutest_record_cmp[T _mutest_ordered](id int, a, b T) {\n")
		b.WriteString("\tif _mutest_hit_file == nil || id <= 0 || id >= len(_mutest_flags) {\n")
		b.WriteString("\t\treturn\n")
		b.WriteString("\t}\n")
		b.WriteString("\t_mutest_record_call(id)\n")
		b.WriteString("\tflags := _mutest_flags[id].Load()\n")
		b.WriteString("\tif a == b {\n")
		b.WriteString("\t\tif flags&_mutest_f_boundary == 0 {\n")
		b.WriteString("\t\t\t_mutest_mark_bits(id, _mutest_f_reached|_mutest_f_boundary)\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\treturn\n")
		b.WriteString("\t}\n")
		b.WriteString("\tif flags&_mutest_f_boundary != 0 {\n")
		b.WriteString("\t\treturn\n")
		b.WriteString("\t}\n")
		b.WriteString("\tisLT := a < b\n")
		b.WriteString("\tisGT := !isLT && a > b\n")
		b.WriteString("\tif _mutest_writes[id].Load() >= _mutest_max_writes {\n")
		b.WriteString("\t\tneed := _mutest_f_reached\n")
		b.WriteString("\t\tif isLT {\n")
		b.WriteString("\t\t\tneed |= _mutest_f_lt\n")
		b.WriteString("\t\t} else if isGT {\n")
		b.WriteString("\t\t\tneed |= _mutest_f_gt\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\tif flags&need == need {\n")
		b.WriteString("\t\t\treturn\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t}\n")
		b.WriteString("\ts := &_mutest_slots[id]\n")
		b.WriteString("\ts.mu.Lock()\n")
		b.WriteString("\tdefer s.mu.Unlock()\n")
		b.WriteString("\tif _mutest_flags[id].Load()&_mutest_f_boundary != 0 {\n")
		b.WriteString("\t\treturn\n")
		b.WriteString("\t}\n")
		b.WriteString("\tbits := _mutest_f_reached\n")
		b.WriteString("\tif !s.hasFirst {\n")
		b.WriteString("\t\ts.hasFirst = true\n")
		b.WriteString("\t\ts.firstA = a\n")
		b.WriteString("\t\ts.firstB = b\n")
		b.WriteString("\t} else {\n")
		b.WriteString("\t\tif prevA, ok := s.firstA.(T); !ok || prevA != a {\n")
		b.WriteString("\t\t\tbits |= _mutest_f_vary_lhs\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\tif prevB, ok := s.firstB.(T); !ok || prevB != b {\n")
		b.WriteString("\t\t\tbits |= _mutest_f_vary_rhs\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t}\n")
		b.WriteString("\tsampleDirty := false\n")
		b.WriteString("\tcanRefine := _mutest_writes[id].Load() < _mutest_max_writes\n")
		b.WriteString("\tif isLT {\n")
		b.WriteString("\t\tbits |= _mutest_f_lt\n")
		b.WriteString("\t\tupdate := !s.hasLT\n")
		b.WriteString("\t\tif !update && canRefine {\n")
		b.WriteString("\t\t\tprevA, okA := s.ltA.(T)\n")
		b.WriteString("\t\t\tprevB, okB := s.ltB.(T)\n")
		b.WriteString("\t\t\tif okA && okB && ((prevB == b && a > prevA) || (prevA == a && b < prevB)) {\n")
		b.WriteString("\t\t\t\tupdate = true\n")
		b.WriteString("\t\t\t}\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\tif update {\n")
		b.WriteString("\t\t\ts.hasLT = true\n")
		b.WriteString("\t\t\ts.ltA = a\n")
		b.WriteString("\t\t\ts.ltB = b\n")
		b.WriteString("\t\t\ts.ltAStr = _mutest_format_val(a)\n")
		b.WriteString("\t\t\ts.ltBStr = _mutest_format_val(b)\n")
		b.WriteString("\t\t\t_mutest_writes[id].Add(1)\n")
		b.WriteString("\t\t\tsampleDirty = true\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t} else if isGT {\n")
		b.WriteString("\t\tbits |= _mutest_f_gt\n")
		b.WriteString("\t\tupdate := !s.hasGT\n")
		b.WriteString("\t\tif !update && canRefine {\n")
		b.WriteString("\t\t\tprevA, okA := s.gtA.(T)\n")
		b.WriteString("\t\t\tprevB, okB := s.gtB.(T)\n")
		b.WriteString("\t\t\tif okA && okB && ((prevB == b && a < prevA) || (prevA == a && b > prevB)) {\n")
		b.WriteString("\t\t\t\tupdate = true\n")
		b.WriteString("\t\t\t}\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\tif update {\n")
		b.WriteString("\t\t\ts.hasGT = true\n")
		b.WriteString("\t\t\ts.gtA = a\n")
		b.WriteString("\t\t\ts.gtB = b\n")
		b.WriteString("\t\t\ts.gtAStr = _mutest_format_val(a)\n")
		b.WriteString("\t\t\ts.gtBStr = _mutest_format_val(b)\n")
		b.WriteString("\t\t\t_mutest_writes[id].Add(1)\n")
		b.WriteString("\t\t\tsampleDirty = true\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t}\n")
		b.WriteString("\t_mutest_mark_bits(id, bits)\n")
		b.WriteString("\tif sampleDirty {\n")
		b.WriteString("\t\t_mutest_flush_samples(id, s)\n")
		b.WriteString("\t}\n")
		b.WriteString("}\n\n")
		b.WriteString("func _mutest_record_cmp_flip[T _mutest_ordered](orig bool, a T) {\n")
		b.WriteString("\tif _mutest_flip_file == \"\" || _mutest_flip_count.Load() >= 8 {\n")
		b.WriteString("\t\treturn\n")
		b.WriteString("\t}\n")
		b.WriteString("\tc := _mutest_flip_calls.Add(1)\n")
		b.WriteString("\tif c > 16 && c&(c-1) != 0 {\n")
		b.WriteString("\t\treturn\n")
		b.WriteString("\t}\n")
		b.WriteString("\t_mutest_record_flip_now(orig, _mutest_format_val(a))\n")
		b.WriteString("}\n")
	}
	for _, h := range helpers {
		origAtEq := isInclusiveOrdered(h.Original)
		b.WriteString("\n")
		fmt.Fprintf(&b, "func _mutest_cmp_%d[T _mutest_ordered](a, b T) bool {\n", h.ID)
		b.WriteString("\t_mutest_init()\n")
		b.WriteString("\tif _mutest_hit_file != nil {\n")
		fmt.Fprintf(&b, "\t\t_mutest_record_cmp(%d, a, b)\n", h.ID)
		b.WriteString("\t} else if _mutest_active != 0 {\n")
		fmt.Fprintf(&b, "\t\t_mutest_check_loop(%d)\n", h.ID)
		b.WriteString("\t}\n")
		fmt.Fprintf(&b, "\tif _mutest_active == %d {\n", h.ID)
		fmt.Fprintf(&b, "\t\tif a == b {\n\t\t\t_mutest_record_cmp_flip(%t, a)\n\t\t}\n", origAtEq)
		fmt.Fprintf(&b, "\t\treturn a %s b\n", h.Mutated.String())
		b.WriteString("\t}\n")
		fmt.Fprintf(&b, "\treturn a %s b\n", h.Original.String())
		b.WriteString("}\n")
	}

	return []byte(b.String())
}

// BuildTestBinary compiles the instrumented package into a test binary.
func (e *Engine) BuildTestBinary(ctx context.Context, pkg *InstrumentedPackage) error {
	return e.buildTestBinary(ctx, pkg, 1)
}

func (e *Engine) buildTestBinary(ctx context.Context, pkg *InstrumentedPackage, buildProcs int) error {
	binPath := filepath.Join(pkg.TempDir, "pkg.test")
	target := pkg.ImportPath
	var dir string
	// In GO111MODULE=off ad-hoc directories outside GOPATH/src, `go list`
	// synthesizes an "_/<abs-path>" ImportPath that `go test` rejects as a
	// package argument; build "." from the package directory instead.
	if strings.HasPrefix(target, "_/") && pkg.Dir != "" {
		target = "."
		dir = pkg.Dir
	}
	args := []string{"test", "-c"}
	if e.buildTags != "" {
		args = append(args, "-tags="+e.buildTags)
	}
	args = append(args, "-overlay="+pkg.OverlayPath, "-vet=off", fmt.Sprintf("-p=%d", max(1, buildProcs)), "-ldflags=-s -w", "-o", binPath, target)
	cmd := process.Command(ctx, "go", args...)
	cmd.Dir = dir
	out, err := process.CombinedOutput(cmd, 64<<10)
	if err != nil {
		return fmt.Errorf("build %s: %w\n%s", pkg.ImportPath, err, out)
	}
	// `go test -c` exits 0 without producing a binary when the package has no
	// test files (it prints "?  pkg [no test files]"). Detect this via stat —
	// never by parsing output — and mark the package so its mutants survive.
	if _, statErr := os.Stat(binPath); statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		pkg.NoTests = true
		return nil
	}
	pkg.BinaryPath = binPath
	return nil
}

// BuildTestBinaries builds test binaries for all packages in parallel.
func (e *Engine) BuildTestBinaries(ctx context.Context, pkgs map[string]*InstrumentedPackage, limits ...int) error {
	workers := runtime.NumCPU()
	if len(limits) > 0 {
		workers = limits[0]
	}
	if workers < 1 {
		return fmt.Errorf("build workers must be positive")
	}
	buildProcs := max(1, workers/max(1, len(pkgs)))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup

launch:
	for _, pkg := range pkgs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break launch
		}
		wg.Add(1)
		go func(p *InstrumentedPackage) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := e.buildTestBinary(ctx, p, buildProcs); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				mu.Unlock()
			}
		}(pkg)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

// CleanupInstrumented removes temp directories for all instrumented packages.
func CleanupInstrumented(pkgs map[string]*InstrumentedPackage) {
	for _, pkg := range pkgs {
		if pkg.TempDir != "" {
			os.RemoveAll(pkg.TempDir)
		}
	}
}
