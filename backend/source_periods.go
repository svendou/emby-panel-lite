package main

import (
	"strings"
)

// Read one bounded set of indexed key ranges, scoped to the selected node.
// Only aggregate failure rates here. Personal recovery, retries and overrides
// never migrate into another device's state.
func (s *sourceStudy) loadPeriods(db dayReader, pool sourcePool, node, day int64) error {
	if len(pool) == 0 {
		return nil
	}
	var args []any
	for i, g := range pool {
		k := periodKey(g.key)
		args = append(args, k+"/", k+"0", i)
	}
	args = append(args, node, day-29, day)
	rows, err := db.Query("WITH groups(lo,hi,idx) AS (VALUES "+strings.Repeat("(?,?,?),", len(pool)-1)+"(?,?,?)) "+
		`SELECT g.idx,d.k,d.day,d.total,d.failed FROM groups g CROSS JOIN route_days d
 WHERE d.k>=g.lo AND d.k<g.hi AND d.node=? AND d.day BETWEEN ? AND ?`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	// Limit the influence of a looping player across all of its networks.
	type deviceDay struct {
		device string
		day    int64
		hour   int
	}
	samples := map[deviceDay]evidenceDay{}
	var parts dayParts
	for rows.Next() {
		var idx int
		var key string
		var d int64
		var total, fail float64
		if err = rows.Scan(&idx, &key, &d, &total, &fail); err != nil {
			return err
		}
		g := pool[idx]
		hour, sample, ok := parsePeriod(key, periodKey(g.key), total, fail)
		if !ok {
			continue
		}
		i := hour / 2
		if parts[i] == nil {
			parts[i] = periodData{}
			s.badDevices[i] = map[string]bool{}
			s.badNetworks[i] = map[string]bool{}
		}
		bucket := deviceDay{g.device, d, hour}
		if sample.fail > 0 {
			s.badDevices[i][g.device] = true
			if g.state.Group.Network != "" {
				s.badNetworks[i][g.state.Group.Network] = true
			}
		}
		v := samples[bucket]
		v.total += sample.total
		v.samples += sample.samples
		v.fail += sample.fail
		samples[bucket] = v
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Scale after grouping so SQLite row order cannot suppress loading failures.
	for bucket, v := range samples {
		part := parts[bucket.hour/2]
		x := part[bucket.day]
		factor := min(1., 6./float64(v.total))
		x.samples += v.samples * factor
		x.fail += v.fail * factor
		x.total += min(6, v.total)
		part[bucket.day] = x
	}
	s.periods = &parts
	return nil
}
func (p periodStats) preferredOver(localRisk bool) bool { return p.Count > 0 && (!localRisk || p.Risk) }

func (s *sourceStudy) period(hour int, day int64, recovered bool) periodStats {
	p := s.periods.evaluate(hour, day, recovered)
	p.Shared = true
	i := hour / 2
	// A single flaky access network must not switch every viewer to VPS.
	p.Diverse = len(s.badDevices[i]) >= 2 && len(s.badNetworks[i]) >= 2
	p.Risk = p.Risk && p.Diverse
	return p
}
