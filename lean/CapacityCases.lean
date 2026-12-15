import Ripsaw

open Ripsaw.Capacity

def main : IO Unit := do
  for slots in [1, 2, 3, 8, 10, 32, 96] do
    for p in [1_000, 10_000, 100_000, 333_333, 1_000_000] do
      for q in [1_000, p, p + 1, p + p / 2, 2 * p - 1, 2 * p, 2 * p + 1,
                slots * p - 1, slots * p, slots * p + 1] do
        IO.println s!"{slots} {q} {p} {budget slots q p}"
