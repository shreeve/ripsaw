import Ripsaw

open Ripsaw.Memory

def readings : List (String × Level) :=
  [("normal", .normal), ("warning", .warning), ("critical", .critical),
   ("high", .high), ("unknown", .unknown)]

-- Every length-three sequence, at each occupancy from empty to full.
-- The third configuration exercises a user-specified ceiling.
def main : IO Unit := do
  for (budget, limit) in [(1, 0), (2, 0), (1, 3)] do
    let regular := if limit == 0 then 4 * budget else limit
    let cap := if limit == 0 then 5 * budget else limit
    for live in [:cap+1] do
      for (x, a) in readings do
        for (y, b) in readings do
          for (z, c) in readings do
            let s := [a,b,c].foldl observe ⟨.normal, false⟩
            let ok := allows s live regular cap
            IO.println s!"{budget} {limit} {live} {x} {y} {z} {s.guarded} {ok}"
