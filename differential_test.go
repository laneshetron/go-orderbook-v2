package orderbook

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files in testdata/")

// op is one command in a randomized or fuzzed sequence.
type op struct {
	kind  uint8 // 0 insert, 1 amend, 2 cancel
	id    OrderID
	side  Side
	price Price
	qty   Qty
}

func (o op) String() string {
	switch o.kind {
	case 0:
		return fmt.Sprintf("insert id=%d %v %d x %d", o.id, o.side, o.price, o.qty)
	case 1:
		return fmt.Sprintf("amend id=%d %d x %d", o.id, o.price, o.qty)
	default:
		return fmt.Sprintf("cancel id=%d", o.id)
	}
}

type result struct {
	trades []Trade
	err    error
}

func applyBook(ob *OrderBook, o op) result {
	switch o.kind {
	case 0:
		t, err := ob.Insert(o.id, o.side, o.price, o.qty)
		return result{t, err}
	case 1:
		t, err := ob.Amend(o.id, o.price, o.qty)
		return result{t, err}
	default:
		return result{nil, ob.Cancel(o.id)}
	}
}

func applyRef(r *refBook, o op) result {
	switch o.kind {
	case 0:
		t, err := r.Insert(o.id, o.side, o.price, o.qty)
		return result{t, err}
	case 1:
		t, err := r.Amend(o.id, o.price, o.qty)
		return result{t, err}
	default:
		return result{nil, r.Cancel(o.id)}
	}
}

var sentinels = []error{ErrDuplicateOrder, ErrUnknownOrder, ErrInvalidSide, ErrInvalidQuantity, ErrPriceOutOfBounds,
	ErrPriceNotOnTick, ErrQuantityOverflow}

func errKind(err error) error {
	if err == nil {
		return nil
	}
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return s
		}
	}
	return err
}

var diffCfg = Config{MinPrice: 2, MaxPrice: 40, TickSize: 2}

// runDifferential applies ops to both books and fails on the first
// divergence in trades, errors or full book state, on any invariant
// violation, or if a rejected command changed the book.
func runDifferential(t *testing.T, ops []op) {
	t.Helper()
	ob, err := New(diffCfg)
	if err != nil {
		t.Fatal(err)
	}
	ref := newRefBook(diffCfg)
	for i, o := range ops {
		before := snapshot(ob.Orders)
		got, want := applyBook(ob, o), applyRef(ref, o)
		if errKind(got.err) != errKind(want.err) {
			t.Fatalf("step %d %v: error %v, reference %v", i, o, got.err, want.err)
		}
		if len(got.trades) != 0 || len(want.trades) != 0 {
			if !reflect.DeepEqual(got.trades, want.trades) {
				t.Fatalf("step %d %v:\n trades    %v\n reference %v", i, o, got.trades, want.trades)
			}
		}
		after := snapshot(ob.Orders)
		if got.err != nil && after != before {
			t.Fatalf("step %d %v: rejected (%v) but book changed\n before %s\n after  %s", i, o, got.err, before, after)
		}
		if refSnap := snapshot(ref.Orders); after != refSnap {
			t.Fatalf("step %d %v: book diverged\n book      %s\n reference %s", i, o, after, refSnap)
		}
		if err := ob.CheckInvariants(); err != nil {
			t.Fatalf("step %d %v: invariant: %v", i, o, err)
		}
	}
}

// randomOps draws commands from a small ID pool and narrow price range so
// that duplicates, unknown IDs, crossing orders, off-tick and out-of-bounds
// prices and invalid quantities all occur often.
func randomOps(rng *rand.Rand, n int) []op {
	ops := make([]op, n)
	for i := range ops {
		o := op{
			id:    OrderID(rng.Intn(40)),
			side:  Side(rng.Intn(2)),
			price: Price(rng.Intn(44)),
			qty:   Qty(rng.Intn(12)),
		}
		switch r := rng.Intn(10); {
		case r < 6:
			o.kind = 0
		case r < 8:
			o.kind = 1
		default:
			o.kind = 2
		}
		if rng.Intn(50) == 0 {
			o.side = Side(2 + rng.Intn(3))
		}
		if rng.Intn(50) == 0 {
			o.qty = -Qty(rng.Intn(5))
		}
		ops[i] = o
	}
	return ops
}

func TestDifferentialRandom(t *testing.T) {
	seeds := 300
	if testing.Short() {
		seeds = 30
	}
	for seed := 0; seed < seeds; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			runDifferential(t, randomOps(rand.New(rand.NewSource(int64(seed))), 400))
		})
	}
}

// boundaryQtys sit at and around the int64 limit, where level totals and
// running sums can overflow.
var boundaryQtys = []Qty{1, 2, MaxQty / 2, MaxQty/2 + 1, MaxQty - 2, MaxQty - 1, MaxQty}

// boundaryOps is randomOps with every quantity drawn from boundaryQtys.
func boundaryOps(rng *rand.Rand, n int) []op {
	ops := randomOps(rng, n)
	for i := range ops {
		ops[i].qty = boundaryQtys[rng.Intn(len(boundaryQtys))]
	}
	return ops
}

func TestDifferentialBoundaryQuantities(t *testing.T) {
	seeds := 200
	if testing.Short() {
		seeds = 20
	}
	for seed := 0; seed < seeds; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			runDifferential(t, boundaryOps(rand.New(rand.NewSource(int64(seed))), 300))
		})
	}
}

// fuzzQty maps a byte to a quantity: small signed values, plus the top of the
// byte range mapped onto boundaryQtys so the fuzzer reaches the int64 limit.
func fuzzQty(b byte) Qty {
	if int(b) >= 0x80-len(boundaryQtys) && b < 0x80 {
		return boundaryQtys[0x7f-b]
	}
	return Qty(int8(b))
}

// decodeOps turns arbitrary fuzz bytes into commands, five bytes per op.
func decodeOps(data []byte) []op {
	var ops []op
	for len(data) >= 5 {
		b := data[:5]
		data = data[5:]
		ops = append(ops, op{
			kind:  b[0] % 3,
			id:    OrderID(b[1] % 64),
			side:  Side(b[2] % 3), // 2 is invalid
			price: Price(int8(b[3])),
			qty:   fuzzQty(b[4]),
		})
	}
	return ops
}

func FuzzDifferential(f *testing.F) {
	f.Add([]byte{0, 1, 0, 10, 5, 0, 2, 1, 12, 3, 1, 1, 0, 8, 4, 2, 1, 0, 0, 0})
	f.Add([]byte{0, 1, 1, 20, 9, 0, 2, 1, 20, 9, 0, 3, 0, 20, 30, 1, 1, 0, 20, 4})
	f.Add([]byte{0, 1, 0, 3, 5, 0, 1, 1, 4, 5, 1, 1, 0, 0x80, 0, 2, 9, 0, 0, 0})
	f.Add([]byte{0, 1, 1, 20, 0x7f, 0, 2, 1, 20, 0x7e, 0, 3, 0, 20, 0x7f, 1, 2, 0, 20, 0x7d})
	f.Fuzz(func(t *testing.T, data []byte) {
		runDifferential(t, decodeOps(data))
	})
}

// TestGoldenTrace replays a fixed seeded sequence and compares every result
// and the final book with testdata/golden_trace.txt. Run with -update to
// regenerate after an intentional behavior change.
func TestGoldenTrace(t *testing.T) {
	ob, err := New(diffCfg)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for i, o := range randomOps(rand.New(rand.NewSource(20261206)), 300) {
		r := applyBook(ob, o)
		fmt.Fprintf(&buf, "%03d %v -> err=%v", i, o, errKind(r.err))
		for _, tr := range r.trades {
			fmt.Fprintf(&buf, " | %d<-%d %v %d x %d", tr.TakerID, tr.MakerID, tr.TakerSide, tr.Price, tr.Qty)
		}
		buf.WriteByte('\n')
	}
	fmt.Fprintf(&buf, "final %s\n", snapshot(ob.Orders))

	path := filepath.Join("testdata", "golden_trace.txt")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -run TestGoldenTrace -update to create it)", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		gl, wl := strings.Split(buf.String(), "\n"), strings.Split(string(want), "\n")
		for i := 0; i < len(gl) && i < len(wl); i++ {
			if gl[i] != wl[i] {
				t.Fatalf("trace differs at line %d:\n got  %s\n want %s", i+1, gl[i], wl[i])
			}
		}
		t.Fatalf("trace length differs: got %d lines, want %d", len(gl), len(wl))
	}
}
