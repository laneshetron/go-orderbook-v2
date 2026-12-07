package orderbook

import (
	"fmt"
	"math/big"
	"sort"
)

// refBook is a deliberately simple reference implementation used for
// differential testing: a flat slice scanned linearly, with an explicit time
// sequence number for priority. It shares no code with OrderBook beyond the
// public types and error values.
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

// fits reports whether adding qty to the resting total at (side, price),
// excluding order skip if non-nil, stays within MaxQty. It sums with math/big rather
// than reasoning about crossing, so it checks OrderBook's shortcut
// independently.
func (r *refBook) fits(side Side, price Price, qty Qty, skip *OrderID) bool {
	total := big.NewInt(int64(qty))
	for _, o := range r.orders {
		if o.Side == side && o.Price == price && (skip == nil || o.ID != *skip) {
			total.Add(total, big.NewInt(int64(o.Qty)))
		}
	}
	return total.Cmp(big.NewInt(int64(MaxQty))) <= 0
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

func (r *refBook) match(id OrderID, side Side, price Price, qty Qty) ([]Trade, Qty) {
	var trades []Trade
	for qty > 0 {
		i := r.bestIndex(side.opposite())
		if i < 0 {
			break
		}
		m := &r.orders[i]
		if (side == BID && price < m.Price) || (side == ASK && price > m.Price) {
			break
		}
		fill := m.Qty
		if qty < fill {
			fill = qty
		}
		m.Qty -= fill
		qty -= fill
		trades = append(trades, Trade{TakerID: id, MakerID: m.ID, TakerSide: side, Price: m.Price, Qty: fill})
		if m.Qty == 0 {
			r.orders = append(r.orders[:i], r.orders[i+1:]...)
		}
	}
	return trades, qty
}

func (r *refBook) rest(id OrderID, side Side, price Price, qty Qty) {
	r.seq++
	r.orders = append(r.orders, refOrder{Order{ID: id, Side: side, Price: price, Qty: qty}, r.seq})
}

func (r *refBook) Insert(id OrderID, side Side, price Price, qty Qty) ([]Trade, error) {
	if side != ASK && side != BID {
		return nil, ErrInvalidSide
	}
	if err := r.validPrice(price); err != nil {
		return nil, err
	}
	if qty <= 0 {
		return nil, ErrInvalidQuantity
	}
	if r.find(id) >= 0 {
		return nil, ErrDuplicateOrder
	}
	// Run the command on a copy and keep it only if the remainder fits.
	trial := r.clone()
	trades, rem := trial.match(id, side, price, qty)
	if rem > 0 && !trial.fits(side, price, rem, nil) {
		return nil, ErrQuantityOverflow
	}
	*r = *trial
	if rem > 0 {
		r.rest(id, side, price, rem)
	}
	return trades, nil
}

func (r *refBook) Amend(id OrderID, price Price, qty Qty) ([]Trade, error) {
	i := r.find(id)
	if i < 0 {
		return nil, ErrUnknownOrder
	}
	if err := r.validPrice(price); err != nil {
		return nil, err
	}
	if qty <= 0 {
		return nil, ErrInvalidQuantity
	}
	o := &r.orders[i]
	if price == o.Price {
		if !r.fits(o.Side, price, qty, &id) {
			return nil, ErrQuantityOverflow
		}
		if qty > o.Qty {
			r.seq++
			o.seq = r.seq
		}
		o.Qty = qty
		return nil, nil
	}
	side := o.Side
	trial := r.clone()
	trial.orders = append(trial.orders[:i], trial.orders[i+1:]...)
	trades, rem := trial.match(id, side, price, qty)
	if rem > 0 && !trial.fits(side, price, rem, nil) {
		return nil, ErrQuantityOverflow
	}
	*r = *trial
	if rem > 0 {
		r.rest(id, side, price, rem)
	}
	return trades, nil
}

func (r *refBook) Cancel(id OrderID) error {
	i := r.find(id)
	if i < 0 {
		return ErrUnknownOrder
	}
	r.orders = append(r.orders[:i], r.orders[i+1:]...)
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
