package mutator_test

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/fchimpan/mutest/mutator"
)

func typedFile(t *testing.T, src string) (*token.FileSet, *ast.File, *types.Info) {
	t.Helper()
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "p.go", "package p\n"+src, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	cfg := types.Config{Importer: importer.Default()}
	if _, err := cfg.Check("p", fs, []*ast.File{f}, info); err != nil {
		t.Fatal(err)
	}
	return fs, f, info
}

func TestTypedComparisonDistinguishesConstants(t *testing.T) {
	fs, f, info := typedFile(t, `func F(x int) bool {return 1<<100 <= 1<<100 && x < 1}`)
	points := (&mutator.ComparisonMutator{}).DiscoverTyped(fs, f, "p.go", "p", info)
	if len(points) != 2 || !points[0].Constant || points[1].Constant {
		t.Fatalf("constant and runtime operands confused: %+v", points)
	}
}

func TestTypedComparisonSkipsUnequalConstants(t *testing.T) {
	for _, tt := range []struct {
		name string
		src  string
		want int
	}{
		{"unequal_huge_int", `func F() bool { return 1<<100 > 0 }`, 0},
		{"unequal_float_precision", `func F() bool { return 9007199254740992.0 < 9007199254740993.0 }`, 0},
		{"unequal_sizeof", `import "unsafe"; func F() bool { return unsafe.Sizeof(byte(0)) < 4 }`, 0},
		{"equal_huge_int_kept", `func F() bool { return 1<<100 <= 1<<100 }`, 1},
		{"equal_sizeof_kept", `import "unsafe"; func F() bool { return unsafe.Sizeof(int(0)) >= unsafe.Sizeof(uintptr(0)) }`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs, f, info := typedFile(t, tt.src)
			points := (&mutator.ComparisonMutator{}).DiscoverTyped(fs, f, "p.go", "p", info)
			if len(points) != tt.want {
				t.Fatalf("got %d points, want %d: %+v", len(points), tt.want, points)
			}
			if tt.want == 1 && !points[0].Constant {
				t.Fatalf("expected kept constant boundary to have Constant=true: %+v", points[0])
			}
		})
	}
}

func TestTypedErrorPropagation(t *testing.T) {
	for _, tt := range []struct {
		name string
		src  string
		want int
	}{
		{
			name: "direct",
			src:  "func F(err error)error{if err!=nil{return err};return nil}",
		},
		{
			name: "swapped",
			src:  "func F(err error)error{if nil!=err{return err};return nil}",
		},
		{
			name: "constant result",
			src:  "func F(err error)(int,error){if err!=nil{return 1+2,err};return 0,nil}",
		},
		{
			name: "nil result",
			src:  "func F(err error)(*int,error){if err!=nil{return nil,err};return nil,nil}",
		},
		{
			name: "wrapped",
			src: `import f "fmt"
func F(err error)error{if err!=nil{return f.Errorf("wrap: %w",err)};return nil}`,
		},
		{
			name: "non error",
			src:  "func F(err *int)*int{if err!=nil{return err};return nil}",
			want: 1,
		},
		{
			name: "different error",
			src:  "func F(err,other error)error{if err!=nil{return other};return nil}",
			want: 1,
		},
		{
			name: "runtime result",
			src:  "func F(err error,n int)(int,error){if err!=nil{return n+1,err};return 0,nil}",
			want: 1,
		},
		{
			name: "non fmt wrapper",
			src: `type formatter struct{}
func(formatter)Errorf(s string,e error)error{return e}
var fmt formatter
func F(err error)error{if err!=nil{return fmt.Errorf("wrap: %w",err)};return nil}`,
			want: 1,
		},
		{
			name: "non-err identifier implementing error",
			src:  "func F(readErr error) error { if readErr != nil { return readErr }; return nil }",
			want: 0,
		},
		{
			name: "empty composite literal zero struct result",
			src:  "type Cfg struct{ Port int }; func F(err error) (Cfg, error) { if err != nil { return Cfg{}, err }; return Cfg{}, nil }",
			want: 0,
		},
		{
			name: "populated composite literal fallback kept",
			src:  "type Cfg struct{ Port int }; func F(err error) (Cfg, error) { if err != nil { return Cfg{Port: 80}, err }; return Cfg{}, nil }",
			want: 1,
		},
		{
			name: "multi-arg fmt.Errorf with pure args",
			src: `import "fmt"
type Req struct{ Path string }
func F(r Req, attempt int, closeErr error) error {
	if closeErr != nil {
		return fmt.Errorf("close %s (try %d/%d): %w", r.Path, attempt, 1+2, closeErr)
	}
	return nil
}`,
			want: 0,
		},
		{
			name: "multi-arg fmt.Errorf with call arg kept",
			src: `import "fmt"
func sideEffect() int { return 1 }
func F(err error) error {
	if err != nil {
		return fmt.Errorf("failed %d: %w", sideEffect(), err)
	}
	return nil
}`,
			want: 1,
		},
		{
			name: "escaped percent-w without real wrap verb kept",
			src: `import "fmt"
func F(s string, err error) error {
	if err != nil {
		return fmt.Errorf("100%%w %s: %v", s, err)
	}
	return nil
}`,
			want: 1,
		},
		{
			name: "naked return with named error result",
			src: `func F(step func() error) (n int, err error) {
	if err = step(); err != nil {
		return
	}
	return 1, nil
}`,
			want: 0,
		},
		{
			name: "naked return when checked error is not a named result kept",
			src: `func F(step func() error) (err error) {
	innerErr := step()
	if innerErr != nil {
		return
	}
	return nil
}`,
			want: 1,
		},
		{
			name: "naked return after mutating non-error named result kept (partial progress)",
			src: `func F(step func() error) (n int, err error) {
	n++
	if err = step(); err != nil {
		return
	}
	return n, nil
}`,
			want: 1,
		},
		{
			name: "fmt.Errorf wrapping a different error argument kept",
			src: `import "fmt"
func F(err, sentinel error) error {
	if err != nil {
		return fmt.Errorf("got %v: %w", err, sentinel)
	}
	return nil
}`,
			want: 1,
		},
		{
			name: "fmt.Errorf dereferencing pointer struct field kept",
			src: `import "fmt"
type Resp struct{ Code int }
func F(resp *Resp, err error) error {
	if err != nil {
		return fmt.Errorf("status %d: %w", resp.Code, err)
	}
	return nil
}`,
			want: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs, f, info := typedFile(t, tt.src)
			points := (&mutator.EqualityMutator{SkipErrPropagation: true}).DiscoverTyped(fs, f, "p.go", "p", info)
			if len(points) != tt.want {
				t.Fatalf("got %d points, want %d", len(points), tt.want)
			}
		})
	}
}
