package main

import (
	"database/sql"
	"time"
)

func billingMonth(t time.Time) string { return t.In(trafficZone).Format("2006-01") }

// Migrate once in the schema transaction. A UTC daily rollup already includes
// its compacted hours/intervals. Use those details only for the split UTC day.
func migrateTrafficBilling(tx *sql.Tx, now time.Time) error {
	var migrated bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='traffic_month_utc')").Scan(&migrated); err != nil || migrated {
		return err
	}
	_, err := tx.Exec(`ALTER TABLE traffic_month RENAME TO traffic_month_utc;
 CREATE TABLE traffic_month(month TEXT PRIMARY KEY,bytes INTEGER NOT NULL,partial INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE traffic_node_month(month TEXT,node_id INTEGER,bytes INTEGER NOT NULL,partial INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(month,node_id));
 CREATE TRIGGER cleanup_node_month AFTER DELETE ON nodes BEGIN DELETE FROM traffic_node_month WHERE node_id=old.id;END;`)
	if err != nil {
		return err
	}

	month := billingMonth(now)
	local := now.In(trafficZone)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, trafficZone).UTC()
	// Retain the whole UTC ledger for the matching month (including deleted
	// nodes), then add only the known eight hours immediately before it.
	_, err = tx.Exec(`WITH edge AS (
 SELECT node_id,sum(bytes) amount FROM traffic_intervals WHERE bucket>=unixepoch(?1) AND bucket<unixepoch(?2) GROUP BY node_id
 UNION ALL SELECT node_id,sum(bytes) FROM traffic_hourly WHERE day=date(?1) AND hour>=16 GROUP BY node_id
 ), detail AS (
 SELECT node_id,sum(bytes) amount FROM traffic_intervals WHERE bucket>=unixepoch(date(?1)) AND bucket<unixepoch(?2) GROUP BY node_id
 UNION ALL SELECT node_id,sum(bytes) FROM traffic_hourly WHERE day=date(?1) GROUP BY node_id
 ), amounts AS (
 SELECT node_id,sum(bytes) amount,0 incomplete FROM traffic_events WHERE created_at>=?1 AND created_at<?3 GROUP BY node_id
 UNION ALL SELECT node_id,sum(bytes),0 FROM traffic_daily WHERE day>=?2 AND day<?3 GROUP BY node_id
 UNION ALL SELECT node_id,amount,0 FROM edge
 UNION ALL SELECT d.node_id,0,1 FROM traffic_daily d LEFT JOIN
 (SELECT node_id,sum(amount) amount FROM detail GROUP BY node_id) v ON v.node_id=d.node_id
 WHERE d.day=date(?1) AND d.bytes>coalesce(v.amount,0)
 )
 INSERT INTO traffic_node_month SELECT ?4,node_id,sum(amount),max(incomplete) FROM amounts GROUP BY node_id`,
		start.Format(time.DateTime), month+"-01", time.Date(local.Year(), local.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), month)
	if err != nil {
		return err
	}
	// The archive may contain bytes from removed nodes. Retain the
	// difference for this UTC month. Never guess which portion of a previous
	// month's missing details belongs to the first eight Beijing hours.
	unassigned := func(start time.Time) (int64, error) {
		var missing int64
		err := tx.QueryRow(`SELECT max(0,coalesce((SELECT bytes FROM traffic_month_utc WHERE month=?1),0)
    - coalesce((SELECT sum(bytes) FROM traffic_events WHERE created_at>=?2 AND created_at<?3),0)
    - coalesce((SELECT sum(bytes) FROM traffic_daily WHERE day>=?2 AND day<?3),0))`,
			start.Format("2006-01"), start.Format(time.DateOnly), start.AddDate(0, 1, 0).Format(time.DateOnly)).Scan(&missing)
		return missing, err
	}
	utcMonth := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, time.UTC)
	extra, err := unassigned(utcMonth)
	if err != nil {
		return err
	}
	previous, err := unassigned(utcMonth.AddDate(0, -1, 0))
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO traffic_month(month,bytes,partial)
 SELECT ?1,coalesce(sum(bytes),0)+?2,(coalesce(max(partial),0) OR ?3)
 FROM traffic_node_month WHERE month=?1`, month, extra, previous > 0)
	return err
}

type nodeTraffic struct {
	Today        float64 `json:"today"`
	Month        float64 `json:"month"`
	Total        float64 `json:"total"`
	PartialToday bool    `json:"partialToday,omitempty"`
	Partial      bool    `json:"partialMonth,omitempty"`
	DirectBytes  int64   `json:"directBytes"`
	RelayBytes   int64   `json:"relayBytes"`
	CFBytes      int64   `json:"cfBytes"`
	MediaBytes   int64   `json:"mediaBytes"`
}

type trafficSummary struct {
	Total        float64               `json:"total"`
	ByNode       map[int64]nodeTraffic `json:"byNode"`
	OtherMonth   float64               `json:"otherMonth,omitempty"`
	PartialMonth bool                  `json:"partialMonth,omitempty"`
}

// Read all columns from the same snapshot as the trend and budget.
func readTrafficSummary(tx *sql.Tx, now time.Time, trend trafficTrend, budget budgetState) (trafficSummary, error) {
	out := trafficSummary{ByNode: make(map[int64]nodeTraffic), OtherMonth: budget.Used}
	month := billingMonth(now)
	if err := tx.QueryRow("SELECT coalesce((SELECT partial FROM traffic_month WHERE month=?),0)", month).Scan(&out.PartialMonth); err != nil {
		return out, err
	}
	rows, err := tx.Query(`SELECT n.id,n.traffic_gb,coalesce(m.bytes,0),coalesce(m.partial,0),e.direct_bytes,e.relay_bytes,e.media_bytes,e.cf_bytes
 FROM nodes n JOIN node_entries e ON e.node_id=n.id LEFT JOIN traffic_node_month m ON m.node_id=n.id AND m.month=?`, month)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, bytes int64
		var rec nodeTraffic
		if err = rows.Scan(&id, &rec.Total, &bytes, &rec.Partial, &rec.DirectBytes, &rec.RelayBytes, &rec.MediaBytes, &rec.CFBytes); err != nil {
			return out, err
		}
		rec.PartialToday = trend.partialByNode[id]
		rec.Today = bytesToGB(trend.todayByNode[id])
		rec.Month = bytesToGB(bytes)
		out.ByNode[id] = rec
		out.Total += rec.Total
		out.OtherMonth -= rec.Month
	}
	return out, rows.Err()
}
