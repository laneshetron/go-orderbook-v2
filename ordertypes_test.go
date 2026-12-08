package orderbook

import (
	"errors"
	"math/rand"
	"reflect"
	"sort"
	"testing"
)

func newBookSTP(t *testing.T, stp SelfTradePrevention) *OrderBook {
	t.Helper()
	ob, err := New(Config{MinPrice: 1, MaxPrice: 1000, TickSize: 1, SelfTrade: stp})
	if err != nil {
		t.Fatal(err)
	}
	return ob
}

func submit(t *testing.T, ob *OrderBook, r Request) Result {
	t.Helper()
	res, err := ob.Submit(r)
	if err != nil {
		t.Fatalf("submit %+v: %v", r, err)
	}
	check(t, ob)
	return res
}

// asks at 100 x 3 (id 1, owner 1) and 101 x 4 (id 2, owner 2)
func twoAsks(t *testing.T, ob *OrderBook) {
	t.Helper()
	submit(t, ob, Request{ID: 1, Owner: 1, Side: ASK, Price: 100, Qty: 3})
	submit(t, ob, Request{ID: 2, Owner: 2, Side: ASK, Price: 101, Qty: 4})
}

func TestIOC(t *testing.T) {
	ob := newBook(t)
	twoAsks(t, ob)
	res := submit(t, ob, Request{ID: 9, Side: BID, Price: 100, Qty: 5, TIF: IOC})
	if len(res.Trades) != 1 || res.Trades[0].Qty != 3 || res.Cancelled != 2 || res.Rested != 0 {
		t.Fatalf("IOC result %+v", res)
	}
	if _, ok := ob.Get(9); ok {
		t.Error("IOC remainder rested")
	}
	// An IOC that cannot trade at all is cancelled whole.
	res = submit(t, ob, Request{ID: 10, Side: BID, Price: 99, Qty: 5, TIF: IOC})
	if res.Trades != nil || res.Cancelled != 5 {
		t.Fatalf("non-crossing IOC %+v", res)
	}
}

func TestFOK(t *testing.T) {
	t.Run("killed leaves book unchanged", func(t *testing.T) {
		ob := newBook(t)
		twoAsks(t, ob)
		before := snapshot(ob.Orders)
		res := submit(t, ob, Request{ID: 9, Side: BID, Price: 101, Qty: 8, TIF: FOK})
		if res.Trades != nil || res.Cancelled != 8 {
			t.Fatalf("FOK result %+v", res)
		}
		if after := snapshot(ob.Orders); after != before {
			t.Fatalf("killed FOK changed book:\n %s\n %s", before, after)
		}
	})
	t.Run("limit excludes deeper levels", func(t *testing.T) {
		ob := newBook(t)
		twoAsks(t, ob)
		if res := submit(t, ob, Request{ID: 9, Side: BID, Price: 100, Qty: 4, TIF: FOK}); res.Cancelled != 4 {
			t.Fatalf("FOK result %+v", res)
		}
	})
	t.Run("fills exactly across levels", func(t *testing.T) {
		ob := newBook(t)
		twoAsks(t, ob)
		res := submit(t, ob, Request{ID: 9, Side: BID, Price: 101, Qty: 7, TIF: FOK})
		if res.Cancelled != 0 || res.Rested != 0 || len(res.Trades) != 2 || ob.Len() != 0 {
			t.Fatalf("FOK result %+v, %d left", res, ob.Len())
		}
	})
}

func TestPostOnly(t *testing.T) {
	ob := newBook(t)
	twoAsks(t, ob)
	before := snapshot(ob.Orders)
	if _, err := ob.Submit(Request{ID: 9, Side: BID, Price: 100, Qty: 1, TIF: PostOnly}); !errors.Is(err, ErrWouldCross) {
		t.Fatalf("crossing post-only: %v", err)
	}
	if after := snapshot(ob.Orders); after != before {
		t.Fatal("rejected post-only changed the book")
	}
	res := submit(t, ob, Request{ID: 9, Side: BID, Price: 99, Qty: 2, TIF: PostOnly})
	if res.Rested != 2 || res.Trades != nil {
		t.Fatalf("resting post-only %+v", res)
	}
	if o, _ := ob.Get(9); o.TIF != PostOnly {
		t.Errorf("resting order lost its time in force: %+v", o)
	}

	// Amending a post-only order to a crossing price is rejected too.
	if _, err := ob.Amend(9, 100, 2); !errors.Is(err, ErrWouldCross) {
		t.Fatalf("crossing post-only amend: %v", err)
	}
	if o, _ := ob.Get(9); o.Price != 99 || o.Qty != 2 {
		t.Errorf("rejected amend changed the order: %+v", o)
	}
	check(t, ob)
}

func TestInvalidTimeInForce(t *testing.T) {
	ob := newBook(t)
	if _, err := ob.Submit(Request{ID: 1, Side: BID, Price: 10, Qty: 1, TIF: TimeInForce(9)}); !errors.Is(err, ErrInvalidTimeInForce) {
		t.Fatalf("err %v", err)
	}
	if ob.Len() != 0 {
		t.Fatal("rejected order rested")
	}
	if _, err := New(Config{MinPrice: 1, MaxPrice: 10, TickSize: 1, SelfTrade: SelfTradePrevention(9)}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("bad STP mode accepted: %v", err)
	}
}

func TestFillReport(t *testing.T) {
	ob := newBook(t)
	twoAsks(t, ob)
	res := submit(t, ob, Request{ID: 9, Owner: 7, Side: BID, Price: 101, Qty: 5})
	want := []Trade{
		{TakerID: 9, MakerID: 1, TakerOwner: 7, MakerOwner: 1, TakerSide: BID, Price: 100, Qty: 3, MakerRemaining: 0},
		{TakerID: 9, MakerID: 2, TakerOwner: 7, MakerOwner: 2, TakerSide: BID, Price: 101, Qty: 2, MakerRemaining: 2},
	}
	if !reflect.DeepEqual(res.Trades, want) {
		t.Fatalf("trades %+v\nwant   %+v", res.Trades, want)
	}
	if res.Rested != 0 || res.Cancelled != 0 {
		t.Errorf("result %+v", res)
	}
}

func TestSelfTradePrevention(t *testing.T) {
	// Book: owner 1 asks 3 @ 100, owner 2 asks 4 @ 101. Owner 1 bids 5 @ 101.
	taker := Request{ID: 9, Owner: 1, Side: BID, Price: 101, Qty: 5}
	cases := []struct {
		mode          SelfTradePrevention
		trades        []Trade
		cancelled     Qty
		rested        Qty
		makersRemoved []OrderID
		left          []OrderID
	}{
		{STPNone,
			[]Trade{{9, 1, 1, 1, BID, 100, 3, 0}, {9, 2, 1, 2, BID, 101, 2, 2}},
			0, 0, nil, []OrderID{2}},
		{STPCancelResting,
			[]Trade{{9, 2, 1, 2, BID, 101, 4, 0}},
			0, 1, []OrderID{1}, []OrderID{9}},
		{STPCancelIncoming,
			nil, 5, 0, nil, []OrderID{1, 2}},
		{STPCancelBoth,
			nil, 5, 0, []OrderID{1}, []OrderID{2}},
	}
	for _, c := range cases {
		t.Run(c.mode.String(), func(t *testing.T) {
			ob := newBookSTP(t, c.mode)
			twoAsks(t, ob)
			res := submit(t, ob, taker)
			if !reflect.DeepEqual(res.Trades, c.trades) {
				t.Errorf("trades %+v\nwant   %+v", res.Trades, c.trades)
			}
			if res.Cancelled != c.cancelled || res.Rested != c.rested {
				t.Errorf("cancelled %d rested %d, want %d / %d", res.Cancelled, res.Rested, c.cancelled, c.rested)
			}
			if got := ids(res.CancelledMakers); !reflect.DeepEqual(got, c.makersRemoved) {
				t.Errorf("makers removed %v, want %v", got, c.makersRemoved)
			}
			var left []OrderID
			for _, s := range []Side{ASK, BID} {
				left = append(left, ids(ob.Orders(s))...)
			}
			if !reflect.DeepEqual(left, c.left) {
				t.Errorf("orders left %v, want %v", left, c.left)
			}
		})
	}

	t.Run("owner zero never self-trades", func(t *testing.T) {
		ob := newBookSTP(t, STPCancelBoth)
		submit(t, ob, Request{ID: 1, Side: ASK, Price: 100, Qty: 1})
		if res := submit(t, ob, Request{ID: 2, Side: BID, Price: 100, Qty: 1}); len(res.Trades) != 1 {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("FOK counts self-trade blocking", func(t *testing.T) {
		ob := newBookSTP(t, STPCancelIncoming)
		twoAsks(t, ob)
		// 7 is available in total, but owner 1's own ask blocks the match.
		res := submit(t, ob, Request{ID: 9, Owner: 1, Side: BID, Price: 101, Qty: 4, TIF: FOK})
		if res.Cancelled != 4 || ob.Len() != 2 {
			t.Fatalf("result %+v, %d resting", res, ob.Len())
		}
	})
	t.Run("FOK skips own orders under cancel-resting", func(t *testing.T) {
		ob := newBookSTP(t, STPCancelResting)
		twoAsks(t, ob)
		res := submit(t, ob, Request{ID: 9, Owner: 1, Side: BID, Price: 101, Qty: 4, TIF: FOK})
		if res.Cancelled != 0 || len(res.Trades) != 1 || len(res.CancelledMakers) != 1 {
			t.Fatalf("result %+v", res)
		}
	})
}

func (m SelfTradePrevention) String() string {
	return [...]string{"None", "CancelResting", "CancelIncoming", "CancelBoth"}[m]
}

// Depth walks the heap best-first; check it against a full sort on many
// random books, for every prefix length.
func TestDepthMatchesSort(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for trial := 0; trial < 200; trial++ {
		ob := newBook(t)
		for i := 0; i < rng.Intn(60); i++ {
			ob.Insert(OrderID(i), BID, Price(1+rng.Intn(80)), Qty(1+rng.Intn(5)))
		}
		all := ob.Depth(BID, 0)
		want := make([]Level, len(all))
		copy(want, all)
		sort.Slice(want, func(i, j int) bool { return want[i].Price > want[j].Price })
		if !reflect.DeepEqual(all, want) || len(all) != ob.Levels(BID) {
			t.Fatalf("depth not sorted: %v", all)
		}
		for n := 1; n <= len(all); n++ {
			if got := ob.Depth(BID, n); !reflect.DeepEqual(got, want[:n]) {
				t.Fatalf("Depth(%d) = %v, want %v", n, got, want[:n])
			}
		}
	}
}

// Liquidity summed across levels can exceed MaxQty even when each level fits.
func TestFOKAcrossLevelsBeyondMaxQty(t *testing.T) {
	ob := newBook(t)
	submit(t, ob, Request{ID: 1, Side: ASK, Price: 49, Qty: MaxQty - 1})
	submit(t, ob, Request{ID: 2, Side: ASK, Price: 50, Qty: 2})
	res := submit(t, ob, Request{ID: 9, Side: BID, Price: 50, Qty: MaxQty, TIF: FOK})
	if res.Cancelled != 0 || len(res.Trades) != 2 || res.Trades[1].Qty != 1 {
		t.Fatalf("FOK result %+v", res)
	}
	if o, _ := ob.Get(2); o.Qty != 1 {
		t.Errorf("ask 2 = %+v, want 1 left", o)
	}
}

// IOC and FOK orders never rest, so a full level at their price must not
// reject them.
func TestNonRestingOrdersIgnoreLevelCapacity(t *testing.T) {
	ob := newBook(t)
	submit(t, ob, Request{ID: 1, Side: BID, Price: 50, Qty: MaxQty})
	for _, tif := range []TimeInForce{IOC, FOK} {
		res, err := ob.Submit(Request{ID: 2, Side: BID, Price: 50, Qty: 5, TIF: tif})
		if err != nil || res.Cancelled != 5 {
			t.Errorf("%v: result %+v, err %v", tif, res, err)
		}
	}
	if _, err := ob.Submit(Request{ID: 2, Side: BID, Price: 50, Qty: 5, TIF: PostOnly}); !errors.Is(err, ErrQuantityOverflow) {
		t.Errorf("PostOnly into full level: %v", err)
	}
	check(t, ob)
}
