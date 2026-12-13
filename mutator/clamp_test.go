package mutator_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/fchimpan/mutest/mutator"
)

func TestClampOnlySkipsProvenIntegerAssignments(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		want int
	}{
		{
			name: "lower",
			body: "func F(x int) int {if x<1 {x=1};return x}",
		},
		{
			name: "lower inclusive",
			body: "func F(x int) int {if x<=1 {x=1};return x}",
		},
		{
			name: "upper",
			body: "func F(x int) int {if x>1 {x=1};return x}",
		},
		{
			name: "upper inclusive",
			body: "func F(x int) int {if x>=1 {x=1};return x}",
		},
		{
			name: "swapped lower",
			body: "func F(x int) int {if 1>x {x=1};return x}",
		},
		{
			name: "swapped lower inclusive",
			body: "func F(x int) int {if 1>=x {x=1};return x}",
		},
		{
			name: "swapped upper",
			body: "func F(x int) int {if 1<x {x=1};return x}",
		},
		{
			name: "swapped upper inclusive",
			body: "func F(x int) int {if 1<=x {x=1};return x}",
		},
		{
			name: "defined integer",
			body: "type N int;func F(x N) N {if x<1 {x=1};return x}",
		},
		{
			name: "constant expression",
			body: "const C=2;func F(x int) int {if x<C {x=1+1};return x}",
		},
		{
			name: "else",
			body: "func F(x int) int {if x<1 {x=1}else{x=9};return x}",
			want: 1,
		},
		{
			name: "float zero",
			body: "func F(x float64) float64 {if x<0 {x=0};return x}",
			want: 1,
		},
		{
			name: "map",
			body: "func F(m map[string]int) {if m[\"k\"]<0 {m[\"k\"]=0}}",
			want: 1,
		},
		{
			name: "different constant",
			body: "func F(x int) int {if x<0 {x=1};return x}",
			want: 1,
		},
		{
			name: "global",
			body: "var x int;func F(){if x<1 {x=1}}",
			want: 1,
		},
		{
			name: "call",
			body: "func C()int{return 1};func F(x int)int{if x<C(){x=C()};return x}",
			want: 1,
		},
		{
			name: "shadowed variable",
			body: "func F(x int){if x<1{for x:=0;x<2;x++{_ = x}}}",
			want: 2,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs := token.NewFileSet()
			f, err := parser.ParseFile(fs, "p.go", "package p\n"+tt.body, 0)
			if err != nil {
				t.Fatal(err)
			}
			info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
			cfg := types.Config{}
			if _, err := cfg.Check("p", fs, []*ast.File{f}, info); err != nil {
				t.Fatal(err)
			}
			points := (&mutator.ComparisonMutator{}).DiscoverTyped(fs, f, "p.go", "p", info)
			if len(points) != tt.want {
				t.Fatalf("got %d points, want %d", len(points), tt.want)
			}
		})
	}
}

func TestClampSkipsVariableLenSliceAndMinMaxPatterns(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		want int
	}{
		// Variable & len/cap clamps
		{
			name: "local var clamped to int param",
			body: "func F(x, limit int) int { if x < limit { x = limit }; return x }",
			want: 0,
		},
		{
			name: "swapped var clamp",
			body: "func F(x, limit int) int { if limit < x { x = limit }; return x }",
			want: 0,
		},
		{
			name: "init stmt var clamp",
			body: "func F(a, b, width int) int { if w := a + b; w > width { width = w }; return width }",
			want: 0,
		},
		{
			name: "len clamp on local int",
			body: "func F(p []byte, chunk int) int { if len(p) < chunk { chunk = len(p) }; return chunk }",
			want: 0,
		},
		{
			name: "cap clamp on local int",
			body: "func F(p []byte, c int) int { if cap(p) > c { c = cap(p) }; return c }",
			want: 0,
		},
		{
			name: "float var clamp kept (signed zero)",
			body: "func F(x, y float64) float64 { if x < y { x = y }; return x }",
			want: 1,
		},
		{
			name: "mismatched var clamp kept",
			body: "func F(x, y, z int) int { if x < y { x = z }; return x }",
			want: 1,
		},
		{
			name: "mismatched len slice kept",
			body: "func F(a, b []byte, n int) int { if len(a) < n { n = len(b) }; return n }",
			want: 1,
		},
		{
			name: "shadowed non-builtin len kept",
			body: "func F(p []byte, n int) int { len := func([]byte) int { return 1 }; if len(p) < n { n = len(p) }; return n }",
			want: 1,
		},
		// Slice & string upper-bound truncation clamps
		{
			name: "string constant truncation",
			body: "func F(s string) string { if len(s) > 3 { s = s[:3] }; return s }",
			want: 0,
		},
		{
			name: "slice var truncation",
			body: "func F(p []byte, n int) []byte { if len(p) > n { p = p[:n] }; return p }",
			want: 0,
		},
		{
			name: "slice zero-low truncation inclusive",
			body: "func F(p []byte, n int) []byte { if len(p) >= n { p = p[0:n] }; return p }",
			want: 0,
		},
		{
			name: "swapped slice var truncation",
			body: "func F(p []byte, n int) []byte { if n < len(p) { p = p[:n] }; return p }",
			want: 0,
		},
		{
			name: "swapped slice var truncation inclusive",
			body: "func F(p []byte, n int) []byte { if n <= len(p) { p = p[:n] }; return p }",
			want: 0,
		},
		{
			name: "wrong direction slice len < n kept",
			body: "func F(p []byte, n int) []byte { if len(p) < n { p = p[:n] }; return p }",
			want: 1,
		},
		{
			name: "wrong direction swapped n > len kept",
			body: "func F(p []byte, n int) []byte { if n > len(p) { p = p[:n] }; return p }",
			want: 1,
		},
		{
			name: "three-index slice truncation kept (changes cap at equality)",
			body: "func F(p []byte, n int) []byte { if len(p) > n { p = p[:n:n] }; return p }",
			want: 1,
		},
		{
			name: "non-zero low index slice kept",
			body: "func F(s string) string { if len(s) > 3 { s = s[1:3] }; return s }",
			want: 1,
		},
		{
			name: "global slice truncation kept",
			body: "var g []byte; func F(n int) { if len(g) > n { g = g[:n] } }",
			want: 1,
		},
		{
			name: "different slice source kept",
			body: "func F(a, b []byte, n int) []byte { if len(a) > n { a = b[:n] }; return a }",
			want: 1,
		},
		// Direct integer Min / Max returns
		{
			name: "direct int Max return",
			body: "func Max(a, b int) int { if a > b { return a }; return b }",
			want: 0,
		},
		{
			name: "direct int Min return inclusive",
			body: "func Min(a, b int) int { if a <= b { return a }; return b }",
			want: 0,
		},
		{
			name: "if-else int Max return",
			body: "func Max(a, b int) int { if a >= b { return a } else { return b } }",
			want: 0,
		},
		{
			name: "direct int constant floor return",
			body: "func Floor0(x int) int { if x < 0 { return 0 }; return x }",
			want: 0,
		},
		{
			name: "two-guard Clamp keeps first guard (observable when lo > hi) and skips final guard",
			body: "func Clamp(v, lo, hi int) int { if v < lo { return lo }; if v > hi { return hi }; return v }",
			want: 1,
		},
		{
			name: "float Max return kept (signed zero)",
			body: "func Max(a, b float64) float64 { if a > b { return a }; return b }",
			want: 1,
		},
		{
			name: "different return constants kept",
			body: "func Cmp(a, b int) int { if a > b { return 1 }; return 0 }",
			want: 1,
		},
		{
			name: "interface return boxing int vs defined Score kept (different dynamic types)",
			body: "type Score int; func NonNegAny(s Score) any { if s <= 0 { return 0 }; return s }",
			want: 1,
		},
		{
			name: "interface return boxing identical Score type skipped",
			body: "type Score int; func MaxAny(a, b Score) any { if a > b { return a }; return b }",
			want: 0,
		},
		{
			name: "defined Score return with untyped constant skipped",
			body: "type Score int; func Floor0(s Score) Score { if s < 0 { return 0 }; return s }",
			want: 0,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs := token.NewFileSet()
			f, err := parser.ParseFile(fs, "p.go", "package p\n"+tt.body, 0)
			if err != nil {
				t.Fatal(err)
			}
			info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
			cfg := types.Config{}
			if _, err := cfg.Check("p", fs, []*ast.File{f}, info); err != nil {
				t.Fatal(err)
			}
			points := (&mutator.ComparisonMutator{}).DiscoverTyped(fs, f, "p.go", "p", info)
			if len(points) != tt.want {
				t.Fatalf("got %d points %+v, want %d", len(points), points, tt.want)
			}
		})
	}
}
