import Ripsaw

open Ripsaw.Handoff

-- Snapshot sizes up to twelve. Withdraw some requests, give some a
-- turn, then let any prefix of those attempts exit. Submit a newcomer
-- after release to check that arrivals cannot enlarge the snapshot.
def main : IO Unit := do
  for jobs in [:13] do
    for cancels in [:jobs+1] do
      for started in [:jobs-cancels+1] do
        let snapshot := List.range jobs
        let owed := (List.range (cancels+started)).foldl discharge snapshot
        for live in [:started+1] do
          IO.println s!"{jobs} {cancels} {started} {live} {owed.length} {mayTakeOver owed live}"
