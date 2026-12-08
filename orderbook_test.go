// Copyright 2024 Lane A. Shetron
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package orderbook

import (
	"errors"
	"math/rand"
	"reflect"
	"testing"
)

func newBook(t testing.TB) *OrderBook {
	t.Helper()
	ob, err := New(Config{MinPrice: 1, MaxPrice: 1000, TickSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	return ob
}

func mustInsert(t *testing.T, ob *OrderBook, id OrderID, s Side, p Price, q Qty) []Trade {
	t.Helper()
	tr, err := ob.Insert(id, s, p, q)
	if err != nil {
		t.Fatalf("insert %d: %v", id, err)
	}
	check(t, ob)
	return tr
}

func check(t *testing.T, ob *OrderBook) {
	t.Helper()
	if err := ob.CheckInvariants(); err != nil {
		t.Fatal(err)
	}
}

func ids(orders []Order) []OrderID {
	var out []OrderID
	for _, o := range orders {
		out = append(out, o.ID)
	}
	return out
}

func TestNewRejectsBadConfig(t *testing.T) {
	for _, c := range []Config{
		{MinPrice: 1, MaxPrice: 10, TickSize: 0},
		{MinPrice: 1, MaxPrice: 10, TickSize: -1},
		{MinPrice: 10, MaxPrice: 1, TickSize: 1},
		{MinPrice: 1, MaxPrice: 10, TickSize: 2},
	} {
		if _, err := New(c); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("New(%+v) = %v, want ErrInvalidConfig", c, err)
		}
	}
}

// Port of the original ask/bid ordering tests, with prices in 0.001 ticks.
func TestPricePriority(t *testing.T) {
	cases := []struct {
		side   Side
		orders [][3]int64 // id, price, expected best after insert
		drain  []Price    // prices in priority order
	}{
		{ASK,
			[][3]int64{{1, 123450, 123450}, {2, 155450, 123450}, {3, 122000, 122000}, {8, 122000, 122000}, {9, 122000, 122000},
				{4, 136000, 122000}, {5, 121000, 121000}, {10, 121000, 121000}, {6, 333000, 121000}, {7, 120999, 120999}},
			[]Price{120999, 121000, 121000, 122000, 122000, 122000, 123450, 136000, 155450, 333000}},
		{BID,
			[][3]int64{{1, 123450, 123450}, {2, 155450, 155450}, {3, 122000, 155450}, {4, 136000, 155450},
				{5, 121000, 155450}, {6, 333000, 333000}, {7, 120999, 333000}},
			[]Price{333000, 155450, 136000, 123450, 122000, 121000, 120999}},
	}
	for _, c := range cases {
		t.Run(c.side.String(), func(t *testing.T) {
			ob, err := New(Config{MinPrice: 1, MaxPrice: 1000000, TickSize: 1})
			if err != nil {
				t.Fatal(err)
			}
			best := ob.BestAsk
			if c.side == BID {
				best = ob.BestBid
			}
			for _, o := range c.orders {
				mustInsert(t, ob, OrderID(o[0]), c.side, Price(o[1]), 1)
				if l, _ := best(); l.Price != Price(o[2]) {
					t.Fatalf("after %d: best %d, want %d", o[0], l.Price, o[2])
				}
			}
			for _, want := range c.drain {
				top := ob.Orders(c.side)[0]
				if top.Price != want {
					t.Fatalf("next best %d, want %d", top.Price, want)
				}
				if err := ob.Cancel(top.ID); err != nil {
					t.Fatal(err)
				}
				check(t, ob)
			}
			if ob.Len() != 0 {
				t.Errorf("%d orders left", ob.Len())
			}
		})
	}
}

func TestBestAndDepth(t *testing.T) {
	ob := newBook(t)
	mustInsert(t, ob, 1, ASK, 105, 3)
	mustInsert(t, ob, 2, ASK, 103, 2)
	mustInsert(t, ob, 3, ASK, 103, 4)
	mustInsert(t, ob, 4, BID, 99, 5)
	mustInsert(t, ob, 5, BID, 101, 1)
	mustInsert(t, ob, 6, BID, 100, 7)

	if b, ok := ob.BestAsk(); !ok || b != (Level{Price: 103, Qty: 6, Orders: 2}) {
		t.Errorf("BestAsk = %+v, %v", b, ok)
	}
	if b, ok := ob.BestBid(); !ok || b != (Level{Price: 101, Qty: 1, Orders: 1}) {
		t.Errorf("BestBid = %+v, %v", b, ok)
	}
	wantBids := []Level{{101, 1, 1}, {100, 7, 1}, {99, 5, 1}}
	if got := ob.Depth(BID, 0); !reflect.DeepEqual(got, wantBids) {
		t.Errorf("bid depth %v, want %v", got, wantBids)
	}
	if got := ob.Depth(ASK, 1); !reflect.DeepEqual(got, []Level{{103, 6, 2}}) {
		t.Errorf("ask depth(1) %v", got)
	}
	if got := ids(ob.Orders(ASK)); !reflect.DeepEqual(got, []OrderID{2, 3, 1}) {
		t.Errorf("ask priority %v, want [2 3 1]", got)
	}
	if ob.Len() != 6 {
		t.Errorf("Len = %d", ob.Len())
	}
}

func TestEmptyBook(t *testing.T) {
	ob := newBook(t)
	if _, ok := ob.BestBid(); ok {
		t.Error("BestBid on empty book")
	}
	if _, ok := ob.BestAsk(); ok {
		t.Error("BestAsk on empty book")
	}
	if d := ob.Depth(ASK, 5); len(d) != 0 {
		t.Errorf("Depth = %v", d)
	}
	check(t, ob)
}

func TestTimePriorityAndPartialFill(t *testing.T) {
	ob := newBook(t)
	mustInsert(t, ob, 1, ASK, 100, 3)
	mustInsert(t, ob, 2, ASK, 100, 4)
	tr := mustInsert(t, ob, 3, BID, 100, 5)
	want := []Trade{
		{TakerID: 3, MakerID: 1, TakerSide: BID, Price: 100, Qty: 3},
		{TakerID: 3, MakerID: 2, TakerSide: BID, Price: 100, Qty: 2},
	}
	if !reflect.DeepEqual(tr, want) {
		t.Fatalf("trades %v, want %v", tr, want)
	}
	if o, ok := ob.Get(2); !ok || o.Qty != 2 {
		t.Errorf("order 2 = %+v, %v; want qty 2", o, ok)
	}
	if _, ok := ob.Get(1); ok {
		t.Error("filled order 1 still resting")
	}
	if _, ok := ob.Get(3); ok {
		t.Error("fully filled taker rested")
	}
}

func TestMultiLevelSweepAtMakerPrices(t *testing.T) {
	ob := newBook(t)
	mustInsert(t, ob, 1, BID, 100, 2)
	mustInsert(t, ob, 2, BID, 98, 2)
	mustInsert(t, ob, 3, BID, 99, 2)
	mustInsert(t, ob, 4, BID, 97, 2)
	tr := mustInsert(t, ob, 5, ASK, 98, 10)
	want := []Trade{
		{TakerID: 5, MakerID: 1, TakerSide: ASK, Price: 100, Qty: 2},
		{TakerID: 5, MakerID: 3, TakerSide: ASK, Price: 99, Qty: 2},
		{TakerID: 5, MakerID: 2, TakerSide: ASK, Price: 98, Qty: 2},
	}
	if !reflect.DeepEqual(tr, want) {
		t.Fatalf("trades %v, want %v", tr, want)
	}
	if o, ok := ob.Get(5); !ok || o != (Order{ID: 5, Side: ASK, Price: 98, Qty: 4}) {
		t.Errorf("residual = %+v, %v", o, ok)
	}
	if b, _ := ob.BestBid(); b.Price != 97 {
		t.Errorf("best bid %d, want 97", b.Price)
	}
}

func TestRejectionsLeaveBookUnchanged(t *testing.T) {
	ob, err := New(Config{MinPrice: 10, MaxPrice: 90, TickSize: 5})
	if err != nil {
		t.Fatal(err)
	}
	mustInsert(t, ob, 1, BID, 50, 3)
	mustInsert(t, ob, 2, ASK, 60, 3)
	before := snapshot(ob.Orders)

	cases := []struct {
		name string
		do   func() error
		want error
	}{
		{"duplicate same side", func() error { _, e := ob.Insert(1, BID, 45, 1); return e }, ErrDuplicateOrder},
		{"duplicate other side", func() error { _, e := ob.Insert(1, ASK, 60, 1); return e }, ErrDuplicateOrder},
		{"invalid side", func() error { _, e := ob.Insert(3, Side(7), 50, 1); return e }, ErrInvalidSide},
		{"zero qty", func() error { _, e := ob.Insert(3, BID, 50, 0); return e }, ErrInvalidQuantity},
		{"negative qty", func() error { _, e := ob.Insert(3, BID, 50, -2); return e }, ErrInvalidQuantity},
		{"below min", func() error { _, e := ob.Insert(3, BID, 5, 1); return e }, ErrPriceOutOfBounds},
		{"above max", func() error { _, e := ob.Insert(3, ASK, 95, 1); return e }, ErrPriceOutOfBounds},
		{"off tick", func() error { _, e := ob.Insert(3, ASK, 61, 1); return e }, ErrPriceNotOnTick},
		{"amend unknown", func() error { _, e := ob.Amend(9, 50, 1); return e }, ErrUnknownOrder},
		{"amend off tick", func() error { _, e := ob.Amend(1, 61, 1); return e }, ErrPriceNotOnTick},
		{"amend out of bounds", func() error { _, e := ob.Amend(1, 100, 1); return e }, ErrPriceOutOfBounds},
		{"amend zero qty", func() error { _, e := ob.Amend(1, 50, 0); return e }, ErrInvalidQuantity},
		{"cancel unknown", func() error { return ob.Cancel(9) }, ErrUnknownOrder},
	}
	for _, c := range cases {
		if err := c.do(); !errors.Is(err, c.want) {
			t.Errorf("%s: err %v, want %v", c.name, err, c.want)
		}
		if after := snapshot(ob.Orders); after != before {
			t.Fatalf("%s changed the book:\n before %s\n after  %s", c.name, before, after)
		}
		check(t, ob)
	}
}

func TestCancel(t *testing.T) {
	ob := newBook(t)
	mustInsert(t, ob, 1, BID, 100, 1)
	mustInsert(t, ob, 2, BID, 100, 1)
	if err := ob.Cancel(1); err != nil {
		t.Fatal(err)
	}
	check(t, ob)
	if err := ob.Cancel(1); !errors.Is(err, ErrUnknownOrder) {
		t.Errorf("second cancel: %v", err)
	}
	if err := ob.Cancel(2); err != nil {
		t.Fatal(err)
	}
	check(t, ob)
	if _, ok := ob.BestBid(); ok {
		t.Error("level not removed after last cancel")
	}
	// The ID may be reused once the order is gone.
	mustInsert(t, ob, 1, ASK, 100, 1)
}

func TestAmendSemantics(t *testing.T) {
	setup := func(t *testing.T) *OrderBook {
		ob := newBook(t)
		mustInsert(t, ob, 1, BID, 100, 5)
		mustInsert(t, ob, 2, BID, 100, 5)
		mustInsert(t, ob, 3, ASK, 103, 4)
		return ob
	}
	amend := func(t *testing.T, ob *OrderBook, id OrderID, p Price, q Qty) []Trade {
		t.Helper()
		tr, err := ob.Amend(id, p, q)
		if err != nil {
			t.Fatal(err)
		}
		check(t, ob)
		return tr
	}

	t.Run("no-op keeps priority", func(t *testing.T) {
		ob := setup(t)
		if tr := amend(t, ob, 1, 100, 5); tr != nil {
			t.Errorf("trades %v", tr)
		}
		if got := ids(ob.Orders(BID)); !reflect.DeepEqual(got, []OrderID{1, 2}) {
			t.Errorf("priority %v", got)
		}
	})
	t.Run("reduction keeps priority", func(t *testing.T) {
		ob := setup(t)
		amend(t, ob, 1, 100, 2)
		if got := ids(ob.Orders(BID)); !reflect.DeepEqual(got, []OrderID{1, 2}) {
			t.Errorf("priority %v", got)
		}
		if l, _ := ob.BestBid(); l.Qty != 7 {
			t.Errorf("level qty %d, want 7", l.Qty)
		}
	})
	t.Run("increase loses priority", func(t *testing.T) {
		ob := setup(t)
		amend(t, ob, 1, 100, 6)
		if got := ids(ob.Orders(BID)); !reflect.DeepEqual(got, []OrderID{2, 1}) {
			t.Errorf("priority %v", got)
		}
		if l, _ := ob.BestBid(); l.Qty != 11 {
			t.Errorf("level qty %d, want 11", l.Qty)
		}
	})
	t.Run("price change loses priority", func(t *testing.T) {
		ob := setup(t)
		mustInsert(t, ob, 4, BID, 101, 1)
		amend(t, ob, 1, 101, 5)
		amend(t, ob, 1, 100, 5)
		if got := ids(ob.Orders(BID)); !reflect.DeepEqual(got, []OrderID{4, 2, 1}) {
			t.Errorf("priority %v", got)
		}
	})
	t.Run("price change can trade", func(t *testing.T) {
		ob := setup(t)
		tr := amend(t, ob, 2, 104, 6)
		want := []Trade{{TakerID: 2, MakerID: 3, TakerSide: BID, Price: 103, Qty: 4}}
		if !reflect.DeepEqual(tr, want) {
			t.Fatalf("trades %v, want %v", tr, want)
		}
		if o, _ := ob.Get(2); o != (Order{ID: 2, Side: BID, Price: 104, Qty: 2}) {
			t.Errorf("residual %+v", o)
		}
	})
	t.Run("price change fully filled leaves nothing", func(t *testing.T) {
		ob := setup(t)
		amend(t, ob, 2, 103, 4)
		if _, ok := ob.Get(2); ok {
			t.Error("fully filled amended order still resting")
		}
		if _, ok := ob.BestAsk(); ok {
			t.Error("ask level not removed")
		}
	})
}

// ---------------------------------------------------------------------------
// benchmarks: each operation measured separately

func benchBook(b *testing.B) *OrderBook {
	ob, err := New(Config{MinPrice: 1, MaxPrice: 1 << 40, TickSize: 1})
	if err != nil {
		b.Fatal(err)
	}
	return ob
}

// Every insert opens a new best level: worst case for the heap.
func BenchmarkInsertNewLevelWorstCase(b *testing.B) {
	ob := benchBook(b)
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		ob.Insert(OrderID(n), BID, Price(n+1), 1)
	}
}

// Non-crossing inserts spread over 10,000 levels.
func BenchmarkInsertAverage(b *testing.B) {
	ob := benchBook(b)
	rng := rand.New(rand.NewSource(1))
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		ob.Insert(OrderID(n), BID, Price(1+rng.Intn(10000)), 1)
	}
}

func prefill(b *testing.B, ob *OrderBook, n int) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < n; i++ {
		if _, err := ob.Insert(OrderID(i), BID, Price(1+rng.Intn(1000)), 1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCancel(b *testing.B) {
	ob := benchBook(b)
	prefill(b, ob, b.N)
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		ob.Cancel(OrderID(n))
	}
}

func BenchmarkAmendReduce(b *testing.B) {
	ob := benchBook(b)
	const size = 1 << 16
	for i := 0; i < size; i++ {
		ob.Insert(OrderID(i), BID, Price(1+i%1000), 1<<40)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		o, _ := ob.Get(OrderID(n % size))
		ob.Amend(o.ID, o.Price, o.Qty-1)
	}
}

func BenchmarkAmendPrice(b *testing.B) {
	ob := benchBook(b)
	const size = 1 << 16
	for i := 0; i < size; i++ {
		ob.Insert(OrderID(i), BID, Price(1+i%1000), 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		ob.Amend(OrderID(n%size), Price(1+(n*7919)%1000), 1)
	}
}

// Each taker order consumes one resting order exactly.
func BenchmarkMatchSingleFill(b *testing.B) {
	ob := benchBook(b)
	for i := 0; i < b.N; i++ {
		ob.Insert(OrderID(i), ASK, Price(1000+i%100), 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		ob.Insert(OrderID(b.N+n), BID, 1<<40, 1)
	}
}

func BenchmarkDepth10(b *testing.B) {
	ob := benchBook(b)
	prefill(b, ob, 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		ob.Depth(BID, 10)
	}
}

func TestLevelQuantityOverflow(t *testing.T) {
	expectOverflow := func(t *testing.T, ob *OrderBook, do func() ([]Trade, error)) {
		t.Helper()
		before := snapshot(ob.Orders)
		tr, err := do()
		if !errors.Is(err, ErrQuantityOverflow) {
			t.Fatalf("err %v, want ErrQuantityOverflow", err)
		}
		if tr != nil {
			t.Fatalf("rejected command traded: %v", tr)
		}
		if after := snapshot(ob.Orders); after != before {
			t.Fatalf("rejected command changed the book:\n before %s\n after  %s", before, after)
		}
		check(t, ob)
	}

	t.Run("insert into full level", func(t *testing.T) {
		ob := newBook(t)
		mustInsert(t, ob, 1, BID, 50, MaxQty)
		expectOverflow(t, ob, func() ([]Trade, error) { return ob.Insert(2, BID, 50, 1) })
		// Exactly filling the level is allowed.
		ob2 := newBook(t)
		mustInsert(t, ob2, 1, BID, 50, MaxQty-1)
		mustInsert(t, ob2, 2, BID, 50, 1)
		if l, _ := ob2.BestBid(); l.Qty != MaxQty {
			t.Fatalf("level qty %d", l.Qty)
		}
	})
	t.Run("crossing order that rests a remainder is never rejected", func(t *testing.T) {
		ob := newBook(t)
		mustInsert(t, ob, 1, ASK, 50, 5)
		mustInsert(t, ob, 2, BID, 49, MaxQty)
		tr := mustInsert(t, ob, 3, BID, 50, MaxQty)
		if len(tr) != 1 || tr[0].Qty != 5 {
			t.Fatalf("trades %v", tr)
		}
		if o, _ := ob.Get(3); o.Qty != MaxQty-5 || o.Price != 50 {
			t.Fatalf("remainder %+v", o)
		}
	})
	t.Run("same-price increase", func(t *testing.T) {
		ob := newBook(t)
		mustInsert(t, ob, 1, BID, 50, MaxQty-10)
		mustInsert(t, ob, 2, BID, 50, 5)
		if _, err := ob.Amend(2, 50, 10); err != nil {
			t.Fatal(err)
		}
		check(t, ob)
		expectOverflow(t, ob, func() ([]Trade, error) { return ob.Amend(2, 50, 11) })
	})
	t.Run("price-change amend", func(t *testing.T) {
		ob := newBook(t)
		mustInsert(t, ob, 1, BID, 50, MaxQty)
		mustInsert(t, ob, 2, BID, 49, 3)
		expectOverflow(t, ob, func() ([]Trade, error) { return ob.Amend(2, 50, 1) })
		if o, _ := ob.Get(2); o.Price != 49 || o.Qty != 3 {
			t.Fatalf("order 2 changed: %+v", o)
		}
	})
	t.Run("price-change amend that trades first", func(t *testing.T) {
		ob := newBook(t)
		mustInsert(t, ob, 1, ASK, 52, 4)
		mustInsert(t, ob, 2, BID, 50, MaxQty)
		mustInsert(t, ob, 3, BID, 49, MaxQty)
		// Crosses the ask, so it can only rest at 52, where no bid level exists.
		tr, err := ob.Amend(3, 52, MaxQty)
		if err != nil || len(tr) != 1 {
			t.Fatalf("trades %v, err %v", tr, err)
		}
		check(t, ob)
	})
}

func TestCheckInvariantsDetectsLevelOverflow(t *testing.T) {
	ob := newBook(t)
	mustInsert(t, ob, 1, BID, 50, MaxQty)
	mustInsert(t, ob, 2, BID, 50-1, 1)
	// Corrupt the book directly: move order 2 into order 1's level.
	e := ob.orders[2]
	o := e.Value.(*order)
	ob.bids.remove(e)
	o.price = 50
	ob.orders[2] = ob.bids.add(o) // wraps the cached total
	if err := ob.CheckInvariants(); err == nil {
		t.Fatal("overflowed level not detected")
	}
}
