// Package orderbook implements a price-time priority limit order book.
//
// Prices are integer ticks and quantities are int64, so matching is exact and
// deterministic. Each side keeps a heap of price levels with a FIFO queue per
// level, and a single ID index spans both sides.
//
// Every mutating call validates its input before changing any state: a call
// that returns an error leaves the book exactly as it was. Trades always
// execute at the resting (maker) order's price.
package orderbook

import (
	"container/heap"
	"container/list"
	"errors"
	"fmt"
	"math"
	"sort"
)

// Price is a price in integer ticks.
type Price int64

// Qty is an order or trade quantity.
type Qty int64

// MaxQty is the largest quantity a single order or a whole price level can
// hold.
const MaxQty = Qty(math.MaxInt64)

// OrderID is a caller-assigned order identifier. It must be unique among the
// orders resting in the book on either side.
type OrderID uint64

// Side is the side of the book an order rests on.
type Side uint8

const (
	ASK Side = iota
	BID
)

func (s Side) valid() bool { return s == ASK || s == BID }

func (s Side) opposite() Side {
	if s == ASK {
		return BID
	}
	return ASK
}

func (s Side) String() string {
	switch s {
	case ASK:
		return "ASK"
	case BID:
		return "BID"
	}
	return fmt.Sprintf("Side(%d)", uint8(s))
}

var (
	ErrInvalidConfig    = errors.New("orderbook: invalid config")
	ErrDuplicateOrder   = errors.New("orderbook: order ID already active")
	ErrUnknownOrder     = errors.New("orderbook: order does not exist")
	ErrInvalidSide      = errors.New("orderbook: invalid side")
	ErrInvalidQuantity  = errors.New("orderbook: quantity must be positive")
	ErrPriceOutOfBounds = errors.New("orderbook: price outside venue bounds")
	ErrPriceNotOnTick   = errors.New("orderbook: price not a multiple of the tick size")
	ErrQuantityOverflow = errors.New("orderbook: price level quantity would exceed MaxQty")
)

// Config holds venue price rules. Prices must lie in [MinPrice, MaxPrice] and
// be multiples of TickSize.
type Config struct {
	MinPrice Price
	MaxPrice Price
	TickSize Price
}

// Order is an immutable snapshot of a resting order. Qty is the remaining
// open quantity.
type Order struct {
	ID    OrderID
	Side  Side
	Price Price
	Qty   Qty
}

// Trade is one fill between an incoming (taker) order and a resting (maker)
// order, at the maker's price.
type Trade struct {
	TakerID   OrderID
	MakerID   OrderID
	TakerSide Side
	Price     Price
	Qty       Qty
}

// Level is an aggregated price level.
type Level struct {
	Price  Price
	Qty    Qty
	Orders int
}

// ---------------------------------------------------------------------------
// internal structures

type order struct {
	id    OrderID
	side  Side
	price Price
	qty   Qty
}

type level struct {
	price  Price
	qty    Qty
	orders list.List // of *order, in time priority
	index  int       // position in the side's heap
}

type levelHeap struct {
	levels []*level
	bid    bool // true: max-heap on price; false: min-heap
}

func (h *levelHeap) Len() int { return len(h.levels) }

func (h *levelHeap) Less(i, j int) bool {
	if h.bid {
		return h.levels[i].price > h.levels[j].price
	}
	return h.levels[i].price < h.levels[j].price
}

func (h *levelHeap) Swap(i, j int) {
	h.levels[i], h.levels[j] = h.levels[j], h.levels[i]
	h.levels[i].index = i
	h.levels[j].index = j
}

func (h *levelHeap) Push(x interface{}) {
	lv := x.(*level)
	lv.index = len(h.levels)
	h.levels = append(h.levels, lv)
}

func (h *levelHeap) Pop() interface{} {
	n := len(h.levels) - 1
	lv := h.levels[n]
	h.levels[n] = nil
	h.levels = h.levels[:n]
	lv.index = -1
	return lv
}

type sideBook struct {
	side   Side
	heap   levelHeap
	levels map[Price]*level
}

func newSideBook(s Side) sideBook {
	return sideBook{
		side:   s,
		heap:   levelHeap{bid: s == BID},
		levels: make(map[Price]*level),
	}
}

func (sb *sideBook) best() *level {
	if len(sb.heap.levels) == 0 {
		return nil
	}
	return sb.heap.levels[0]
}

// add appends o to the back of its price level, creating the level if needed.
func (sb *sideBook) add(o *order) *list.Element {
	lv, ok := sb.levels[o.price]
	if !ok {
		lv = &level{price: o.price}
		lv.orders.Init()
		heap.Push(&sb.heap, lv)
		sb.levels[o.price] = lv
	}
	lv.qty += o.qty
	return lv.orders.PushBack(o)
}

// remove unlinks e from its level and deletes the level if it becomes empty.
func (sb *sideBook) remove(e *list.Element) {
	o := e.Value.(*order)
	lv := sb.levels[o.price]
	lv.orders.Remove(e)
	lv.qty -= o.qty
	if lv.orders.Len() == 0 {
		heap.Remove(&sb.heap, lv.index)
		delete(sb.levels, o.price)
	}
}

// ---------------------------------------------------------------------------
// OrderBook

// OrderBook is a two-sided limit order book. It is not safe for concurrent use.
type OrderBook struct {
	cfg    Config
	asks   sideBook
	bids   sideBook
	orders map[OrderID]*list.Element
}

// New returns an empty book with the given venue rules.
func New(cfg Config) (*OrderBook, error) {
	if cfg.TickSize <= 0 {
		return nil, fmt.Errorf("%w: tick size %d must be positive", ErrInvalidConfig, cfg.TickSize)
	}
	if cfg.MinPrice > cfg.MaxPrice {
		return nil, fmt.Errorf("%w: min price %d above max price %d", ErrInvalidConfig, cfg.MinPrice, cfg.MaxPrice)
	}
	if cfg.MinPrice%cfg.TickSize != 0 || cfg.MaxPrice%cfg.TickSize != 0 {
		return nil, fmt.Errorf("%w: price bounds must be multiples of the tick size", ErrInvalidConfig)
	}
	return &OrderBook{
		cfg:    cfg,
		asks:   newSideBook(ASK),
		bids:   newSideBook(BID),
		orders: make(map[OrderID]*list.Element),
	}, nil
}

// Config returns the venue rules the book was created with.
func (ob *OrderBook) Config() Config { return ob.cfg }

func (ob *OrderBook) book(s Side) *sideBook {
	if s == ASK {
		return &ob.asks
	}
	return &ob.bids
}

func (ob *OrderBook) checkPrice(p Price) error {
	if p < ob.cfg.MinPrice || p > ob.cfg.MaxPrice {
		return fmt.Errorf("%w: %d not in [%d, %d]", ErrPriceOutOfBounds, p, ob.cfg.MinPrice, ob.cfg.MaxPrice)
	}
	if p%ob.cfg.TickSize != 0 {
		return fmt.Errorf("%w: %d (tick %d)", ErrPriceNotOnTick, p, ob.cfg.TickSize)
	}
	return nil
}

func checkQty(q Qty) error {
	if q <= 0 {
		return fmt.Errorf("%w: %d", ErrInvalidQuantity, q)
	}
	return nil
}

func crosses(taker Side, limit, resting Price) bool {
	if taker == BID {
		return limit >= resting
	}
	return limit <= resting
}

func (ob *OrderBook) wouldCross(side Side, price Price) bool {
	lv := ob.book(side.opposite()).best()
	return lv != nil && crosses(side, price, lv.price)
}

// checkCapacity rejects a command whose resting remainder could push the
// total of its price level past MaxQty. replaced is quantity already in that
// level that the command removes (an amended order's old quantity).
//
// Only a non-crossing order can join an existing level. An order that
// crosses on arrival can only rest at a price where its own side has no
// level, since the book is never crossed (every resting bid is below the
// best ask, which a crossing bid's limit is at or above), and a new level's
// total is at most one order's quantity. So the check is exact: it rejects
// nothing that would fit.
func (ob *OrderBook) checkCapacity(side Side, price Price, qty, replaced Qty) error {
	if ob.wouldCross(side, price) {
		return nil
	}
	lv, ok := ob.book(side).levels[price]
	if !ok {
		return nil
	}
	if lv.qty-replaced > MaxQty-qty {
		return fmt.Errorf("%w: level %v %d holds %d, adding %d", ErrQuantityOverflow, side, price, lv.qty-replaced, qty)
	}
	return nil
}

// match executes an incoming order against the opposite side and returns the
// trades and the unfilled remainder. Inputs must already be validated; match
// cannot fail.
func (ob *OrderBook) match(id OrderID, side Side, price Price, qty Qty) ([]Trade, Qty) {
	var trades []Trade
	opp := ob.book(side.opposite())
	for qty > 0 {
		lv := opp.best()
		if lv == nil || !crosses(side, price, lv.price) {
			break
		}
		for qty > 0 && lv.orders.Len() > 0 {
			e := lv.orders.Front()
			m := e.Value.(*order)
			fill := m.qty
			if qty < fill {
				fill = qty
			}
			m.qty -= fill
			lv.qty -= fill
			qty -= fill
			trades = append(trades, Trade{TakerID: id, MakerID: m.id, TakerSide: side, Price: lv.price, Qty: fill})
			if m.qty == 0 {
				delete(ob.orders, m.id)
				opp.remove(e) // deletes lv from the heap when it empties
			}
		}
	}
	return trades, qty
}

func (ob *OrderBook) rest(o *order) {
	ob.orders[o.id] = ob.book(o.side).add(o)
}

// Insert submits a good-till-cancelled limit order. It matches against the
// opposite side first; any remainder rests at the back of its price level.
func (ob *OrderBook) Insert(id OrderID, side Side, price Price, qty Qty) ([]Trade, error) {
	if !side.valid() {
		return nil, fmt.Errorf("%w: %d", ErrInvalidSide, side)
	}
	if err := ob.checkPrice(price); err != nil {
		return nil, err
	}
	if err := checkQty(qty); err != nil {
		return nil, err
	}
	if _, ok := ob.orders[id]; ok {
		return nil, fmt.Errorf("%w: %d", ErrDuplicateOrder, id)
	}
	if err := ob.checkCapacity(side, price, qty, 0); err != nil {
		return nil, err
	}

	trades, rem := ob.match(id, side, price, qty)
	if rem > 0 {
		ob.rest(&order{id: id, side: side, price: price, qty: rem})
	}
	return trades, nil
}

// Amend changes a resting order's price and/or remaining quantity. qty is the
// new open quantity, not a delta; to remove an order use Cancel.
//
// Insert and Amend reject with ErrQuantityOverflow, before any change, a
// command whose remainder would push its price level's total past MaxQty.
//
// Priority rules:
//   - same price and quantity: no-op, priority kept, no trades;
//   - same price, lower quantity: reduced in place, priority kept;
//   - same price, higher quantity: moved to the back of its level;
//   - new price: removed and re-submitted as an incoming order with the same
//     ID, so it may trade; any remainder rests at the back of the new level.
func (ob *OrderBook) Amend(id OrderID, price Price, qty Qty) ([]Trade, error) {
	e, ok := ob.orders[id]
	if !ok {
		return nil, fmt.Errorf("%w: %d", ErrUnknownOrder, id)
	}
	if err := ob.checkPrice(price); err != nil {
		return nil, err
	}
	if err := checkQty(qty); err != nil {
		return nil, err
	}

	o := e.Value.(*order)
	sb := ob.book(o.side)
	switch {
	case price == o.price && qty == o.qty:
		return nil, nil
	case price == o.price && qty < o.qty:
		sb.levels[o.price].qty -= o.qty - qty
		o.qty = qty
		return nil, nil
	case price == o.price:
		// A resting price cannot cross, so no matching is needed.
		if err := ob.checkCapacity(o.side, price, qty, o.qty); err != nil {
			return nil, err
		}
		sb.remove(e)
		o.qty = qty
		ob.orders[id] = sb.add(o)
		return nil, nil
	}

	if err := ob.checkCapacity(o.side, price, qty, 0); err != nil {
		return nil, err
	}
	sb.remove(e)
	delete(ob.orders, id)
	trades, rem := ob.match(id, o.side, price, qty)
	if rem > 0 {
		ob.rest(&order{id: id, side: o.side, price: price, qty: rem})
	}
	return trades, nil
}

// Cancel removes a resting order.
func (ob *OrderBook) Cancel(id OrderID) error {
	e, ok := ob.orders[id]
	if !ok {
		return fmt.Errorf("%w: %d", ErrUnknownOrder, id)
	}
	ob.book(e.Value.(*order).side).remove(e)
	delete(ob.orders, id)
	return nil
}

// ---------------------------------------------------------------------------
// read API

// Get returns a snapshot of a resting order.
func (ob *OrderBook) Get(id OrderID) (Order, bool) {
	e, ok := ob.orders[id]
	if !ok {
		return Order{}, false
	}
	o := e.Value.(*order)
	return Order{ID: o.id, Side: o.side, Price: o.price, Qty: o.qty}, true
}

// Len returns the number of resting orders on both sides.
func (ob *OrderBook) Len() int { return len(ob.orders) }

func levelOf(lv *level) Level {
	return Level{Price: lv.price, Qty: lv.qty, Orders: lv.orders.Len()}
}

// BestBid returns the highest bid level, if any.
func (ob *OrderBook) BestBid() (Level, bool) { return ob.bestOf(BID) }

// BestAsk returns the lowest ask level, if any.
func (ob *OrderBook) BestAsk() (Level, bool) { return ob.bestOf(ASK) }

func (ob *OrderBook) bestOf(s Side) (Level, bool) {
	lv := ob.book(s).best()
	if lv == nil {
		return Level{}, false
	}
	return levelOf(lv), true
}

// Depth returns up to n levels of one side, best price first. n <= 0 returns
// every level. It costs O(L log L) for L levels on that side.
func (ob *OrderBook) Depth(s Side, n int) []Level {
	sb := ob.book(s)
	out := make([]Level, 0, len(sb.heap.levels))
	for _, lv := range sb.heap.levels {
		out = append(out, levelOf(lv))
	}
	sort.Slice(out, func(i, j int) bool {
		if s == BID {
			return out[i].Price > out[j].Price
		}
		return out[i].Price < out[j].Price
	})
	if n > 0 && n < len(out) {
		out = out[:n]
	}
	return out
}

// Orders returns every resting order on one side in priority order: best
// price first, then time.
func (ob *OrderBook) Orders(s Side) []Order {
	var out []Order
	sb := ob.book(s)
	for _, l := range ob.Depth(s, 0) {
		for e := sb.levels[l.Price].orders.Front(); e != nil; e = e.Next() {
			o := e.Value.(*order)
			out = append(out, Order{ID: o.id, Side: o.side, Price: o.price, Qty: o.qty})
		}
	}
	return out
}

// CheckInvariants verifies the book's internal consistency: heap order and
// indices, level maps, cached level totals, the ID index, venue price rules,
// and that the book is not crossed. It is O(n) and meant for tests and
// debugging.
func (ob *OrderBook) CheckInvariants() error {
	seen := 0
	for _, s := range []Side{ASK, BID} {
		sb := ob.book(s)
		if sb.side != s || sb.heap.bid != (s == BID) {
			return fmt.Errorf("%v book misconfigured", s)
		}
		if len(sb.levels) != len(sb.heap.levels) {
			return fmt.Errorf("%v: %d levels in map, %d in heap", s, len(sb.levels), len(sb.heap.levels))
		}
		for i, lv := range sb.heap.levels {
			if lv.index != i {
				return fmt.Errorf("%v: level %d has index %d at heap position %d", s, lv.price, lv.index, i)
			}
			if i > 0 && sb.heap.Less(i, (i-1)/2) {
				return fmt.Errorf("%v: heap order violated at position %d", s, i)
			}
			if sb.levels[lv.price] != lv {
				return fmt.Errorf("%v: level map entry for %d does not match heap", s, lv.price)
			}
			if err := ob.checkPrice(lv.price); err != nil {
				return fmt.Errorf("%v: level price: %v", s, err)
			}
			if lv.orders.Len() == 0 {
				return fmt.Errorf("%v: empty level %d", s, lv.price)
			}
			var total Qty
			for e := lv.orders.Front(); e != nil; e = e.Next() {
				o := e.Value.(*order)
				if o.qty <= 0 {
					return fmt.Errorf("order %d has non-positive quantity %d", o.id, o.qty)
				}
				if o.side != s || o.price != lv.price {
					return fmt.Errorf("order %d (%v @ %d) filed under %v @ %d", o.id, o.side, o.price, s, lv.price)
				}
				if o.qty > MaxQty-total {
					return fmt.Errorf("%v: level %d total exceeds MaxQty", s, lv.price)
				}
				if ob.orders[o.id] != e {
					return fmt.Errorf("order %d missing from or stale in ID index", o.id)
				}
				total += o.qty
				seen++
			}
			if total != lv.qty {
				return fmt.Errorf("%v: level %d caches qty %d, orders sum to %d", s, lv.price, lv.qty, total)
			}
		}
	}
	if seen != len(ob.orders) {
		return fmt.Errorf("ID index has %d entries, book holds %d orders", len(ob.orders), seen)
	}
	if bid, ask := ob.bids.best(), ob.asks.best(); bid != nil && ask != nil && bid.price >= ask.price {
		return fmt.Errorf("book crossed: bid %d >= ask %d", bid.price, ask.price)
	}
	return nil
}
