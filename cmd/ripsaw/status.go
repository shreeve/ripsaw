package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
)

type jobView struct {
	Solo    bool   `json:"solo,omitempty"`
	ID      int    `json:"id"`
	Label   string `json:"label"`
	Weight  int    `json:"weight"`
	Total   int    `json:"total"`
	Waiting int    `json:"waiting"`
	Running int    `json:"running"`
	Done    int    `json:"done"`
	Failed  int    `json:"failed"`
	Held    string `json:"held,omitempty"`
}
type taskView struct {
	Job     int     `json:"job"`
	Index   int     `json:"index"`
	Try     int     `json:"try"`
	PID     int     `json:"pid"`
	Seconds float64 `json:"seconds"`
	CPU     float64 `json:"cpus"`
	Misses  int     `json:"missed_samples,omitempty"`
	Pending bool    `json:"pending"`
}
type snapshot struct {
	Solo      *soloView   `json:"solo,omitempty"`
	PID       int         `json:"pid"`
	Automatic bool        `json:"automatic"`
	Idle      string      `json:"idle"`
	Host      *meter.Host `json:"host,omitempty"`
	Budget    int         `json:"budget"`
	Balance   float64     `json:"balance"`
	Limit     int         `json:"max_live"`
	Interval  int64       `json:"sample_ms"`
	Pressure  bool        `json:"memory_pressure"`
	Warning   string      `json:"warning,omitempty"`
	Jobs      []jobView   `json:"jobs"`
	Tasks     []taskView  `json:"tasks"`
}

func view(j *pool.Job) jobView {
	return jobView{j.Solo, j.ID, j.Label, j.Weight, j.Count, j.Waiting(), j.Running, j.Done, j.Failed, j.Blocked()}
}

func durationText(d time.Duration) string {
	label := d.String()
	if d > 0 && d%time.Minute == 0 {
		label = strings.TrimSuffix(label, "0s")
		if d%time.Hour == 0 {
			label = strings.TrimSuffix(label, "0m")
		}
	}
	return label
}

func (s *server) status() *snapshot {
	p := s.pool
	v := &snapshot{
		Solo: s.soloStatus(), PID: os.Getpid(), Automatic: s.cfg.limit == 0, Idle: durationText(s.cfg.idle),
		Host: s.host, Budget: p.Budget, Balance: p.Free(), Limit: p.MaxLive,
		Interval: p.Period.Milliseconds(), Pressure: p.Pressure, Warning: s.warning,
		Jobs: []jobView{}, Tasks: []taskView{},
	}
	for _, j := range p.Jobs {
		row := view(j)
		if row.Waiting > 0 {
			row.Held = p.JobBlocked(j)
			if row.Held == "" {
				row.Held = p.Blocked()
			}
		}
		v.Jobs = append(v.Jobs, row)
	}
	for t, r := range s.procs {
		v.Tasks = append(v.Tasks, taskView{t.Job.ID, t.Index, t.Try, r.pid, time.Since(t.Started).Seconds(), t.Rate, t.Misses, t.Pending})
	}
	sort.Slice(v.Tasks, func(i, j int) bool { return v.Tasks[i].PID < v.Tasks[j].PID })
	return v
}

func (v *snapshot) write(w io.Writer) {
	fmt.Fprintf(w, "CPU balance %s of %d   •   %d/%d tasks live   •   %d ms sample\n", balanceText(v.Balance), v.Budget, len(v.Tasks), v.Limit, v.Interval)
	mode := "fixed"
	if v.Automatic {
		mode = "automatic"
	}
	idle := v.Idle
	if idle == "0s" {
		idle = "never"
	}
	fmt.Fprintf(w, "Pool PID %d   •   %s live limit   •   idle exit %s\n", v.PID, mode, idle)
	if v.Solo != nil {
		fmt.Fprintln(w, v.Solo.message())
	}
	if h := v.Host; h != nil {
		fmt.Fprintf(w, "Host  %s busy   •   %s idle   •   %d logical CPUs\n", decimal(h.Busy), decimal(h.Idle), h.CPUs)
	}
	if v.Pressure {
		fmt.Fprintln(w, "Memory pressure limits new starts.")
	}
	if v.Warning != "" {
		fmt.Fprintln(w, v.Warning)
	}
	if len(v.Jobs) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(tw, "ID\tJOB\tWAITING\tLIVE\tDONE\tFAILED\tHELD BY")
	for _, j := range v.Jobs {
		if j.Solo {
			j.Label += " [SOLO]"
		}
		fmt.Fprintf(tw, "%d\t%s\t%d\t%d\t%d\t%d\t%s\n", j.ID, j.Label, j.Waiting, j.Running, j.Done, j.Failed, j.Held)
	}
	tw.Flush()
	if len(v.Tasks) == 0 {
		return
	}
	fmt.Fprintln(tw, "JOB\tTASK\tTRY\tPID\tAGE\tLATEST CPU")
	for _, t := range v.Tasks {
		reading := decimal(t.CPU)
		if t.Pending {
			reading = "starting (1)"
		}
		if t.Misses >= 3 {
			reading = "estimate (1)"
		} else if t.Misses > 0 {
			reading += " (stale)"
		}
		fmt.Fprintf(tw, "%d\t%d\t%d\t%d\t%ss\t%s\n", t.Job, t.Index, t.Try, t.PID, decimal(t.Seconds), reading)
	}
	tw.Flush()
}
