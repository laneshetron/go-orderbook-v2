# go-orderbook-v2

A price-time priority limit order book in Go, using a heap of price levels with a FIFO queue per level.

- Prices are integer ticks (`Price`, int64) and quantities are `Qty` (int64), so matching is exact.
- Venue rules (`MinPrice`, `MaxPrice`, `TickSize`, self-trade prevention) are set once in `Config`.
- Every call validates its input before changing anything: a call that returns an error leaves the book unchanged.
- A price level's total quantity is capped at `MaxQty` (int64 max); an order or amendment whose remainder would exceed it is rejected with `ErrQuantityOverflow` before anything changes.
- Order IDs are caller-assigned and unique across both sides of the book.
- Trades execute at the resting (maker) order's price.

```
go get github.com/laneshetron/go-orderbook-v2
```

## Usage

```go
import orderbook "github.com/laneshetron/go-orderbook-v2"

ob, err := orderbook.New(orderbook.Config{
	MinPrice: 1, MaxPrice: 99, TickSize: 1,
	SelfTrade: orderbook.STPCancelIncoming,
})

res, err := ob.Submit(orderbook.Request{
	ID: 1, Owner: 42, Side: orderbook.BID, Price: 45, Qty: 100, TIF: orderbook.IOC,
})
// res.Trades, res.Rested, res.Cancelled, res.CancelledMakers

trades, err := ob.Insert(2, orderbook.ASK, 60, 10) // GTC, no owner
res, err = ob.Amend(2, 58, 8)                       // new price and open quantity
err = ob.Cancel(2)

best, ok := ob.BestBid()             // Level{Price, Qty, Orders}
levels := ob.Depth(orderbook.ASK, 5) // best first, O(k log k) for k levels
order, ok := ob.Get(1)               // immutable snapshot
```

### Time in force

| TIF | Unfilled remainder |
|---|---|
| `GTC` | Rests at the back of its price level |
| `IOC` | Cancelled, reported in `Result.Cancelled` |
| `FOK` | The whole order is cancelled unless it can fill completely; checked before anything changes |
| `PostOnly` | Rests; an order that would trade on arrival is rejected with `ErrWouldCross` |

An IOC remainder or a killed FOK is a normal result, not an error. IOC and FOK orders never rest, so the level-capacity check does not apply to them.

### Self-trade prevention

When an incoming order would trade with a resting order from the same nonzero `Owner`:

| Mode | Effect |
|---|---|
| `STPNone` (default) | Trade normally |
| `STPCancelResting` | Cancel the resting order and keep matching |
| `STPCancelIncoming` | Stop and cancel the incoming remainder |
| `STPCancelBoth` | Cancel the resting order and the incoming remainder |

Resting orders cancelled this way are listed in `Result.CancelledMakers`. Owner 0 means no owner and is never treated as a self-trade.

### Amendment rules

| Change | Effect |
|---|---|
| Same price and quantity | No-op; priority kept |
| Same price, lower quantity | Reduced in place; priority kept |
| Same price, higher quantity | Moved to the back of its level |
| New price | Re-submitted with the same ID, owner and TIF; may trade; remainder joins the back of the new level |

`Amend` takes the new open quantity, not a change. A post-only order amended to a price that would trade is rejected and left unchanged. Use `Cancel` to remove an order.

### Fill reports

Each `Trade` carries both order IDs and owners, the taker's side, the execution price and quantity, and `MakerRemaining`, the maker's open quantity after the fill.

## Testing

- Unit tests cover price/time priority, partial and multi-level fills, duplicate IDs, every rejection path, cancels, each amendment rule, every time in force and every self-trade mode.
- `TestDifferentialRandom` runs random command sequences, under each self-trade mode, against a simple slice-based reference book (`reference_test.go`). After every command it compares the full result, errors and the whole book, checks `CheckInvariants`, and confirms that rejected commands changed nothing. The reference checks FOK by matching on a copy of the book, independently of the real pre-check.
- `FuzzDifferential` runs the same check on fuzzed input: `go test -run '^$' -fuzz FuzzDifferential -fuzztime 60s`.
- `TestGoldenTrace` replays a fixed seeded GTC sequence against `testdata/golden_trace.txt`. Regenerate it after an intentional behavior change with `go test -run TestGoldenTrace -update`.
- CI runs gofmt, vet and race-enabled tests on Go 1.18 and the latest stable release, plus a 60-second fuzz run.

## Benchmarks

Each operation is measured separately. To compare two versions, run each with `-count 10` and compare with `benchstat`:

```
go test -run '^$' -bench . -benchmem -count 10 > new.txt
benchstat old.txt new.txt
```

```
cpu: Apple M4 Max
BenchmarkInsertNewLevelWorstCase-14    	 3218389	       368.9 ns/op	     313 B/op	       3 allocs/op
BenchmarkInsertAverage-14              	 7226916	       213.3 ns/op	     151 B/op	       2 allocs/op
BenchmarkCancel-14                     	10251361	       162.2 ns/op	       0 B/op	       0 allocs/op
BenchmarkAmendReduce-14                	25473087	        46.63 ns/op	       0 B/op	       0 allocs/op
BenchmarkAmendPrice-14                 	 9563295	       119.9 ns/op	      95 B/op	       1 allocs/op
BenchmarkMatchSingleFill-14            	 5107158	       306.2 ns/op	     112 B/op	       2 allocs/op
BenchmarkDepth10-14                    	 5742776	       206.4 ns/op	     496 B/op	       2 allocs/op
```

## License

This project is licensed under the MIT License. See the LICENSE file for details.
