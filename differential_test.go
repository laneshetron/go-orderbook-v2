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
	kind  uint8 // 0 submit, 1 amend, 2 cancel
	id    OrderID
	owner OwnerID
	side  Side
	price Price
	qty   Qty
	tif   TimeInForce
}

func (o op) request() Request {
	return Request{ID: o.id, Owner: o.owner, Side: o.side, Price: o.price, Qty: o.qty, TIF: o.tif}
}

func (o op) String() string {
	switch o.kind {
	case 0:
		if o.owner != 0 || o.tif != GTC {
			return fmt.Sprintf("submit id=%d owner=%d %v %d x %d %v", o.id, o.owner, o.side, o.price, o.qty, o.tif)
		}
		return fmt.Sprintf("insert id=%d %v %d x %d", o.id, o.side, o.price, o.qty)
	case 1:
		return fmt.Sprintf("amend id=%d %d x %d", o.id, o.price, o.qty)
	default:
		return fmt.Sprintf("cancel id=%d", o.id)
	}
}

type result struct {
	Result
	err error
}

func applyBook(ob *OrderBook, o op) result {
	switch o.kind {
	case 0:
		r, err := ob.Submit(o.request())
		return result{r, err}
	case 1:
		r, err := ob.Amend(o.id, o.price, o.qty)
		return result{r, err}
	default:
		return result{Result{}, ob.Cancel(o.id)}
	}
}

func applyRef(r *refBook, o op) result {
	switch o.kind {
	case 0:
		res, err := r.Submit(o.request())
		return result{res, err}
	case 1:
		res, err := r.Amend(o.id, o.price, o.qty)
		return result{res, err}
	default:
		return result{Result{}, r.Cancel(o.id)}
	}
}

var sentinels = []error{ErrDuplicateOrder, ErrUnknownOrder, ErrInvalidSide, ErrInvalidQuantity,
	ErrInvalidTimeInForce, ErrPriceOutOfBounds, ErrPriceNotOnTick, ErrWouldCross, ErrQuantityOverflow}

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

func cfgWith(stp SelfTradePrevention) Config {
	c := diffCfg
	c.SelfTrade = stp
	return c
}

// runDifferential applies ops to both books and fails on the first
// divergence in trades, errors or full book state, on any invariant
// violation, or if a rejected command changed the book.
func runDifferential(t *testing.T, cfg Config, ops []op) {
	t.Helper()
	ob, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ref := newRefBook(cfg)
	for i, o := range ops {
		before := snapshot(ob.Orders)
		got, want := applyBook(ob, o), applyRef(ref, o)
		if errKind(got.err) != errKind(want.err) {
			t.Fatalf("step %d %v: error %v, reference %v", i, o, got.err, want.err)
		}
		if !reflect.DeepEqual(got.Result, want.Result) {
			t.Fatalf("step %d %v:\n result    %+v\n reference %+v", i, o, got.Result, want.Result)
		}
		if o.kind == 0 && got.err == nil && o.tif == FOK && got.Cancelled != 0 && got.Cancelled != o.qty {
			t.Fatalf("step %d %v: FOK partially cancelled: %+v", i, o, got.Result)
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
// prices and invalid quantities all occur often. With rich set it also draws
// owners and every time in force; without it, the draws match the original
// GTC-only generator so the golden trace stays comparable.
func randomOps(rng *rand.Rand, n int, rich bool) []op {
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
		if rich {
			o.owner = OwnerID(rng.Intn(4))
			o.tif = TimeInForce(rng.Intn(4))
			if rng.Intn(50) == 0 {
				o.tif = TimeInForce(4 + rng.Intn(3))
			}
		}
		ops[i] = o
	}
	return ops
}

var stpModes = []SelfTradePrevention{STPNone, STPCancelResting, STPCancelIncoming, STPCancelBoth}

func TestDifferentialRandom(t *testing.T) {
	seeds := 100
	if testing.Short() {
		seeds = 10
	}
	for _, stp := range stpModes {
		for seed := 0; seed < seeds; seed++ {
			stp, seed := stp, seed
			t.Run(fmt.Sprintf("stp-%d/seed-%d", stp, seed), func(t *testing.T) {
				runDifferential(t, cfgWith(stp), randomOps(rand.New(rand.NewSource(int64(seed))), 400, true))
			})
		}
	}
}

// boundaryQtys sit at and around the int64 limit, where level totals and
// running sums can overflow.
var boundaryQtys = []Qty{1, 2, MaxQty / 2, MaxQty/2 + 1, MaxQty - 2, MaxQty - 1, MaxQty}

// boundaryOps is randomOps with every quantity drawn from boundaryQtys.
func boundaryOps(rng *rand.Rand, n int) []op {
	ops := randomOps(rng, n, true)
	for i := range ops {
		ops[i].qty = boundaryQtys[rng.Intn(len(boundaryQtys))]
	}
	return ops
}

func TestDifferentialBoundaryQuantities(t *testing.T) {
	seeds := 50
	if testing.Short() {
		seeds = 5
	}
	for _, stp := range stpModes {
		for seed := 0; seed < seeds; seed++ {
			stp, seed := stp, seed
			t.Run(fmt.Sprintf("stp-%d/seed-%d", stp, seed), func(t *testing.T) {
				runDifferential(t, cfgWith(stp), boundaryOps(rand.New(rand.NewSource(int64(seed))), 300))
			})
		}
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

// decodeFuzz turns arbitrary bytes into a config and commands: the first
// byte picks the self-trade mode, then six bytes per op.
func decodeFuzz(data []byte) (Config, []op) {
	if len(data) == 0 {
		return diffCfg, nil
	}
	cfg := cfgWith(stpModes[data[0]%4])
	data = data[1:]
	var ops []op
	for len(data) >= 6 {
		b := data[:6]
		data = data[6:]
		ops = append(ops, op{
			kind:  b[0] % 3,
			id:    OrderID(b[1] % 64),
			side:  Side(b[2] % 3), // 2 is invalid
			owner: OwnerID(b[2] / 3 % 4),
			price: Price(int8(b[3])),
			qty:   fuzzQty(b[4]),
			tif:   TimeInForce(b[5] % 5), // 4 is invalid
		})
	}
	return cfg, ops
}

func FuzzDifferential(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0, 10, 5, 0, 0, 2, 1, 12, 3, 0, 1, 1, 0, 8, 4, 0, 2, 1, 0, 0, 0, 0})
	f.Add([]byte{1, 0, 1, 4, 20, 9, 0, 0, 2, 4, 20, 9, 0, 0, 3, 3, 20, 30, 1, 1, 1, 0, 20, 4, 0})
	f.Add([]byte{2, 0, 1, 3, 10, 5, 0, 0, 2, 4, 10, 8, 2, 0, 3, 4, 10, 8, 1, 0, 4, 1, 8, 3, 3})
	f.Add([]byte{3, 0, 1, 0, 3, 5, 3, 0, 2, 4, 4, 5, 0, 1, 1, 0, 0x80, 0, 0, 2, 9, 0, 0, 0, 0})
	// FOK across two levels whose total exceeds MaxQty.
	f.Add([]byte{0, 0, 1, 0, 20, 0x7e, 0, 0, 2, 0, 22, 0x7d, 0, 0, 3, 1, 22, 0x7f, 2})
	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, ops := decodeFuzz(data)
		runDifferential(t, cfg, ops)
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
	for i, o := range randomOps(rand.New(rand.NewSource(20261206)), 300, false) {
		r := applyBook(ob, o)
		fmt.Fprintf(&buf, "%03d %v -> err=%v", i, o, errKind(r.err))
		for _, tr := range r.Trades {
			fmt.Fprintf(&buf, " | %d<-%d %v %d x %d", tr.TakerID, tr.MakerID, tr.TakerSide, tr.Price, tr.Qty)
		}
		buf.WriteByte('\n')
	}
	// Formatted explicitly so the file does not depend on struct layout.
	short := func(s Side) string {
		var parts []string
		for _, o := range ob.Orders(s) {
			parts = append(parts, fmt.Sprintf("{%d %v %d %d}", o.ID, o.Side, o.Price, o.Qty))
		}
		return "[" + strings.Join(parts, " ") + "]"
	}
	fmt.Fprintf(&buf, "final asks=%s bids=%s\n", short(ASK), short(BID))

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
