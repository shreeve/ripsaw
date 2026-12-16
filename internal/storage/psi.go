package storage

import (
	"strconv"
	"strings"
)

func total(data []byte, class string) *uint64 {
	var out *uint64
	seen := false
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != class {
			continue
		}
		if seen {
			return nil
		}
		seen = true
		for _, kv := range fields[1:] {
			key, val, ok := strings.Cut(kv, "=")
			if ok && key == "total" {
				n, e := strconv.ParseUint(val, 10, 64)
				if e != nil || out != nil {
					return nil
				}
				out = &n
			}
		}
	}
	return out
}

func physical(data []byte) (Amount, bool) {
	var a Amount
	reads, writes := false, false
	for _, line := range strings.Split(string(data), "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok || (key != "read_bytes" && key != "write_bytes") {
			continue
		}
		n, e := strconv.ParseUint(strings.TrimSpace(val), 10, 64)
		if e != nil {
			return Amount{}, false
		}
		switch key {
		case "read_bytes":
			if reads {
				return Amount{}, false
			}
			reads, a.Read = true, n
		case "write_bytes":
			if writes {
				return Amount{}, false
			}
			writes, a.Write = true, n
		}
	}
	return a, reads && writes
}

func groupIO(data []byte) *Amount {
	var total Amount
	devices := make(map[[2]uint64]bool)
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil
		}
		ma, mi, ok := strings.Cut(fields[0], ":")
		if !ok {
			return nil
		}
		major, e := strconv.ParseUint(ma, 10, 32)
		minor, f := strconv.ParseUint(mi, 10, 32)
		key := [2]uint64{major, minor}
		if e != nil || f != nil || devices[key] {
			return nil
		}
		devices[key] = true
		reads, writes := false, false
		for _, kv := range fields[1:] {
			key, val, ok := strings.Cut(kv, "=")
			if !ok || (key != "rbytes" && key != "wbytes") {
				continue
			}
			n, e := strconv.ParseUint(val, 10, 64)
			if e != nil {
				return nil
			}
			switch key {
			case "rbytes":
				if reads || total.Read+n < total.Read {
					return nil
				}
				reads = true
				total.Read += n
			case "wbytes":
				if writes || total.Write+n < total.Write {
					return nil
				}
				writes = true
				total.Write += n
			}
		}
		if !reads || !writes {
			return nil
		}
		found = true
	}
	if !found {
		return nil
	}
	return &total
}
