import Ripsaw

open Ripsaw.Label

def main : IO Unit := do
  for a in [:5] do
    for b in [:5] do
      for c in [:5] do
        for live in [:6] do
          let before := ceiling [a,b,c]
          let after := ceiling [a,c]
          IO.println s!"{a} {b} {c} {live} {before} {permits before live} {after} {permits after live}"
