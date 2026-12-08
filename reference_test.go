package orderbook

import (
	"fmt"
	"math/big"
	"sort"
)

// refBook is a deliberately simple reference implementation used for
// differential testing: a flat slice scanned linearly, with an explicit time
// sequence number for priority. It shares no code with OrderBook beyond the
// public types and error values. Fill-or-kill is checked by running the match
// on a copy of the book, rather than by a separate preflight.
type refBook struct {
	cfg    Config
	orders []refOrder
	seq    uint64
}

type refOrder struct {
	Order
	seq uint64
}

func newRefBook(cfg Config) *refBook { return &refBook{cfg: cfg} }

func (r *refBook) clone() *refBook {
	c := *r
	c.orders = append([]refOrder(nil), r.orders...)
	return &c
}

// levelFits reports whether the resting total at (side, price), excluding
// order skip if non-nil, plus extra stays within MaxQty. It sums with
// math/big rather than reasoning about crossing, so it checks OrderBook's
// shortcut independently.
func (r *refBook) levelFits(side Side, price Price, extra Qty, skip *OrderID) bool {
	total := big.NewInt(int64(extra))
	for _, o := range r.orders {
		if o.Side == side && o.Price == price && (skip == nil || o.ID != *skip) {
			total.Add(total, big.NewInt(int64(o.Qty)))
		}
	}
	return total.Cmp(big.NewInt(int64(MaxQty))) <= 0
}

// tryExecute runs the order on a copy of the book and keeps the copy only if
// any resting remainder fits in its level.
func (r *refBook) tryExecute(o Order) (Result, error) {
	trial := r.clone()
	res := trial.execute(o)
	if res.Rested > 0 && !trial.levelFits(o.Side, o.Price, 0, nil) {
		return Result{}, ErrQuantityOverflow
	}
	*r = *trial
	return res, nil
}

func (r *refBook) find(id OrderID) int {
	for i := range r.orders {
		if r.orders[i].ID == id {
			return i
		}
	}
	return -1
}

func (r *refBook) validPrice(p Price) error {
	if p < r.cfg.MinPrice || p > r.cfg.MaxPrice {
		return ErrPriceOutOfBounds
	}
	if p%r.cfg.TickSize != 0 {
		return ErrPriceNotOnTick
	}
	return nil
}

// better reports whether a has priority over b on the same side.
func better(a, b refOrder) bool {
	if a.Price != b.Price {
		if a.Side == BID {
			return a.Price > b.Price
		}
		return a.Price < b.Price
	}
	return a.seq < b.seq
}

func (r *refBook) bestIndex(s Side) int {
	best := -1
	for i, o := range r.orders {
		if o.Side == s && (best < 0 || better(o, r.orders[best])) {
			best = i
		}
	}
	return best
}

func refCrosses(side Side, limit, resting Price) bool {
	if side == BID {
		return limit >= resting
	}
	return limit <= resting
}

func (r *refBook) delete(i int) { r.orders = append(r.orders[:i], r.orders[i+1:]...) }

// match returns the remainder and whether self-trade prevention stopped it.
func (r *refBook) match(res *Result, o Order) (Qty, bool) {
	qty := o.Qty
	for qty > 0 {
		i := r.bestIndex(o.Side.opposite())
		if i < 0 || !refCrosses(o.Side, o.Price, r.orders[i].Price) {
			break
		}
		m := &r.orders[i]
		if r.cfg.SelfTrade != STPNone && o.Owner != 0 && o.Owner == m.Owner {
			cancelMaker := r.cfg.SelfTrade == STPCancelResting || r.cfg.SelfTrade == STPCancelBoth
			if cancelMaker {
				res.CancelledMakers = append(res.CancelledMakers, m.Order)
				r.delete(i)
			}
			if r.cfg.SelfTrade != STPCancelResting {
				return qty, true
			}
			continue
		}
		fill := m.Qty
		if qty < fill {
			fill = qty
		}
		m.Qty -= fill
		qty -= fill
		res.Trades = append(res.Trades, Trade{
			TakerID: o.ID, MakerID: m.ID, TakerOwner: o.Owner, MakerOwner: m.Owner,
			TakerSide: o.Side, Price: m.Price, Qty: fill, MakerRemaining: m.Qty,
		})
		if m.Qty == 0 {
			r.delete(i)
		}
	}
	return qty, false
}

func (r *refBook) execute(o Order) Result {
	if o.TIF == FOK {
		trial := r.clone()
		var res Result
		if rem, stopped := trial.match(&res, o); rem > 0 || stopped {
			return Result{Cancelled: o.Qty}
		}
		*r = *trial
		return res
	}
	var res Result
	rem, stopped := r.match(&res, o)
	switch {
	case rem == 0:
	case stopped || o.TIF == IOC:
		res.Cancelled = rem
	default:
		r.seq++
		o.Qty = rem
		r.orders = append(r.orders, refOrder{o, r.seq})
		res.Rested = rem
	}
	return res
}

func (r *refBook) wouldCross(side Side, price Price) bool {
	i := r.bestIndex(side.opposite())
	return i >= 0 && refCrosses(side, price, r.orders[i].Price)
}

func (r *refBook) Submit(q Request) (Result, error) {
	if q.Side != ASK && q.Side != BID {
		return Result{}, ErrInvalidSide
	}
	if q.TIF > PostOnly {
		return Result{}, ErrInvalidTimeInForce
	}
	if err := r.validPrice(q.Price); err != nil {
		return Result{}, err
	}
	if q.Qty <= 0 {
		return Result{}, ErrInvalidQuantity
	}
	if r.find(q.ID) >= 0 {
		return Result{}, ErrDuplicateOrder
	}
	if q.TIF == PostOnly && r.wouldCross(q.Side, q.Price) {
		return Result{}, ErrWouldCross
	}
	return r.tryExecute(Order{ID: q.ID, Owner: q.Owner, Side: q.Side, Price: q.Price, Qty: q.Qty, TIF: q.TIF})
}

func (r *refBook) Amend(id OrderID, price Price, qty Qty) (Result, error) {
	i := r.find(id)
	if i < 0 {
		return Result{}, ErrUnknownOrder
	}
	if err := r.validPrice(price); err != nil {
		return Result{}, err
	}
	if qty <= 0 {
		return Result{}, ErrInvalidQuantity
	}
	o := &r.orders[i]
	if price == o.Price {
		if !r.levelFits(o.Side, price, qty, &id) {
			return Result{}, ErrQuantityOverflow
		}
		if qty > o.Qty {
			r.seq++
			o.seq = r.seq
		}
		o.Qty = qty
		return Result{Rested: qty}, nil
	}
	if o.TIF == PostOnly && r.wouldCross(o.Side, price) {
		return Result{}, ErrWouldCross
	}
	next := o.Order
	next.Price, next.Qty = price, qty
	trial := r.clone()
	trial.delete(i)
	res, err := trial.tryExecute(next)
	if err != nil {
		return Result{}, err
	}
	*r = *trial
	return res, nil
}

func (r *refBook) Cancel(id OrderID) error {
	i := r.find(id)
	if i < 0 {
		return ErrUnknownOrder
	}
	r.delete(i)
	return nil
}

func (r *refBook) Orders(s Side) []Order {
	var side []refOrder
	for _, o := range r.orders {
		if o.Side == s {
			side = append(side, o)
		}
	}
	sort.Slice(side, func(i, j int) bool { return better(side[i], side[j]) })
	var out []Order
	for _, o := range side {
		out = append(out, o.Order)
	}
	return out
}

// snapshot renders the whole book, in priority order, for comparison.
func snapshot(orders func(Side) []Order) string {
	return fmt.Sprintf("asks=%v bids=%v", orders(ASK), orders(BID))
}
