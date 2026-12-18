import Ripsaw

open Ripsaw.MemoryNeed

-- Sizes in GiB with the 1 GiB margin. Each live task belongs to its own
-- job. A use above the need raises that job's need to the use in Go,
-- which leaves the same zero reservation as truncated subtraction.
def main : IO Unit := do
  let tasks := (List.range 3).flatMap fun n => (List.range 3).map fun u => Task.mk n u
  let lives := [[]] ++ tasks.map ([·]) ++ tasks.flatMap fun a => tasks.map ([a, ·])
  for live in lives do
    let cells := live.flatMap fun t => [t.need, t.use]
    let padded := cells ++ List.replicate (4 - cells.length) 0
    let shape := " ".intercalate (padded.map toString)
    for need in [:4] do
      for behind in [false, true] do
        for reading in [:10] do
          let free := if reading = 0 then none else some (reading - 1)
          IO.println s!"{live.length} {shape} {need} {behind} {free.isSome} {free.getD 0} {reserved live} {holds 1 free live need behind}"
