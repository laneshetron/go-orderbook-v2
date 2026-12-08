# go-orderbook-v2

A price-time priority limit order book in Go, using a heap of price levels with a FIFO queue per level.

- Prices are integer ticks (`Price`, int64) and quantities are `Qty` (int64), so matching is exact.
- Venue rules (`MinPrice`, `MaxPrice`, `TickSize`) are checked when an order arrives.
- Every call validates its input before changing anything: a call that returns an error leaves the book unchanged.
- A price level's total quantity is capped at `MaxQty` (int64 max); an order or amendment whose remainder would exceed it is rejected with `ErrQuantityOverflow` before anything changes.
- Order IDs are caller-assigned and unique across both sides of the book.
- Trades execute at the resting (maker) order's price.

## Usage

```go
ob, err := orderbook.New(orderbook.Config{MinPrice: 1, MaxPrice: 99, TickSize: 1})
trades, err := ob.Insert(1, orderbook.BID, 45, 100) // GTC limit order
trades, err = ob.Amend(1, 46, 80)                   // new price and open quantity
err = ob.Cancel(1)

best, ok := ob.BestBid()            // Level{Price, Qty, Orders}
levels := ob.Depth(orderbook.ASK, 5) // best first
order, ok := ob.Get(1)              // immutable snapshot
```

### Amendment rules

| Change | Effect |
|---|---|
| Same price and quantity | No-op; priority kept |
| Same price, lower quantity | Reduced in place; priority kept |
| Same price, higher quantity | Moved to the back of its level |
| New price | Re-submitted with the same ID; may trade; remainder joins the back of the new level |

`Amend` takes the new open quantity, not a change. Use `Cancel` to remove an order.

## Testing

- Unit tests cover price/time priority, partial and multi-level fills, duplicate IDs, every rejection path, cancels and each amendment rule.
- `TestDifferentialRandom` runs random command sequences against a simple slice-based reference book (`reference_test.go`). After every command it compares trades, errors and the full book, checks `CheckInvariants`, and confirms that rejected commands changed nothing.
- `FuzzDifferential` runs the same check on fuzzed input: `go test -run '^$' -fuzz FuzzDifferential -fuzztime 60s`.
- `TestGoldenTrace` replays a fixed seeded sequence against `testdata/golden_trace.txt`. Regenerate it after an intentional behavior change with `go test -run TestGoldenTrace -update`.

## Benchmarks

```
cpu: Apple M4 Max
BenchmarkInsertNewLevelWorstCase-14    	 3373227	       354.6 ns/op	     291 B/op	       3 allocs/op
BenchmarkInsertAverage-14              	 7906059	       225.5 ns/op	     156 B/op	       2 allocs/op
BenchmarkCancel-14                     	10432968	       163.0 ns/op	       0 B/op	       0 allocs/op
BenchmarkAmendReduce-14                	21878330	        55.59 ns/op	       0 B/op	       0 allocs/op
BenchmarkAmendPrice-14                 	10067750	       114.8 ns/op	      79 B/op	       1 allocs/op
BenchmarkMatchSingleFill-14            	 6965145	       257.8 ns/op	      48 B/op	       1 allocs/op
BenchmarkDepth10-14                    	   23041	     52171 ns/op	   24672 B/op	       4 allocs/op
```

`Depth` sorts every level on the side (1,000 levels above). It is fine for snapshots but not for per-event use.

## License

This project is licensed under the MIT License. See the LICENSE file for details.
