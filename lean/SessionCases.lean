import Ripsaw

open Ripsaw.Session

def main : IO Unit := do
  for prior in [0, 1, 3, 10, 100] do
    for carried in [0, 2, 35] do
      for pending in [0, 1, 10] do
        for direct in [0, 1, 5, 13] do
          for raw in [0, 1, prior, prior + direct, prior + direct + pending, 120] do
            let s : Counter := ⟨prior + carried + pending, carried, pending⟩
            let t := scan s raw direct
            IO.println s!"{s.total} {carried} {pending} {raw} {direct} {t.total} {t.carried} {t.pending} {decide (usable s t)}"
