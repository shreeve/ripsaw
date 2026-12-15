import Ripsaw

open Ripsaw.Accounting

-- Drive the public Go API with the same integer rates. Include both
-- neighbors of the noise cutoff and the last full token in each budget.
def main : IO Unit := do
  for budget in [1, 2, 3, 4, 8, 10, 64, 96] do
    let edge := (budget - 1) * 1_000_000
    let rates := [0, 1, 9_999, 10_000, 10_001, 125_000, 999_999, 1_000_000,
                  edge - 1, edge, edge + 1, edge + 1_000_000, edge + 1_500_000]
    for prev in rates do
      for curr in rates do
        let a : Window := ⟨0, prev⟩
        let b : Window := ⟨0, curr⟩
        let before := free budget a b
        let after := if before ≥ 1_000_000 then free budget (launch a) (launch b) else before
        -- For an initial hold, compare a return to the previous rate
        -- with a sustained change to the current rate.
        let rebound := free budget b a
        let sustained := free budget b b
        IO.println s!"{budget} {prev} {curr} {before} {after} {rebound} {sustained}"
