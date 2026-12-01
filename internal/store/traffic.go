package store

// v0.16 流量统计: the whole gateway's traffic (every connection through
// sing-box), per outbound node, and this host's own NIC counters. The API
// accumulates deltas in memory and flushes them here in coarse hourly
// buckets (UPSERT +=), so the write volume stays at a few small
// transactions per hour whatever the poll cadence.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

const migrationV18 = `CREATE TABLE gateway_traffic_hourly (
	hour INTEGER PRIMARY KEY,
	up INTEGER NOT NULL DEFAULT 0, down INTEGER NOT NULL DEFAULT 0,
	direct_up INTEGER NOT NULL DEFAULT 0, direct_down INTEGER NOT NULL DEFAULT 0,
	proxied_up INTEGER NOT NULL DEFAULT 0, proxied_down INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE node_traffic_hourly (
	ref TEXT NOT NULL, hour INTEGER NOT NULL,
	up INTEGER NOT NULL DEFAULT 0, down INTEGER NOT NULL DEFAULT 0,
	hop_up INTEGER NOT NULL DEFAULT 0, hop_down INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (ref, hour)
) WITHOUT ROWID;
CREATE TABLE node_traffic_daily (
	ref TEXT NOT NULL, day INTEGER NOT NULL,
	up INTEGER NOT NULL DEFAULT 0, down INTEGER NOT NULL DEFAULT 0,
	hop_up INTEGER NOT NULL DEFAULT 0, hop_down INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (ref, day)
) WITHOUT ROWID;
CREATE TABLE host_traffic_hourly (
	hour INTEGER PRIMARY KEY,
	iface TEXT NOT NULL DEFAULT '',
	rx INTEGER NOT NULL DEFAULT 0, tx INTEGER NOT NULL DEFAULT 0
);
ALTER TABLE server_extras ADD COLUMN traffic_mode TEXT NOT NULL DEFAULT 'both';
ALTER TABLE server_extras ADD COLUMN warn_pcts TEXT NOT NULL DEFAULT '[80,95]';`

const (
	kvTrafficState = "traffic_state"
	kvHostTraffic  = "host_traffic"
)

// Traffic counting modes of a quota (which NIC direction is billed).
const (
	TrafficModeBoth = "both" // rx + tx
	TrafficModeOut  = "out"  // tx only (e.g. Google Cloud: ingress is free)
	TrafficModeIn   = "in"   // rx only
)

// DefaultWarnPercents are the quota warning thresholds when none are set.
func DefaultWarnPercents() []int { return []int{80, 95} }

// ValidTrafficMode reports whether m is one of the counting modes.
func ValidTrafficMode(m string) bool {
	return m == TrafficModeBoth || m == TrafficModeOut || m == TrafficModeIn
}

// GatewayBucket is the gateway traffic of one hour (or a sum of hours).
// up/down are exact (sing-box totals); direct/proxied are the parts
// attributed to the direct outbound and to node / relay exits.
type GatewayBucket struct {
	Up          int64 `json:"up"`
	Down        int64 `json:"down"`
	DirectUp    int64 `json:"directUp"`
	DirectDown  int64 `json:"directDown"`
	ProxiedUp   int64 `json:"proxiedUp"`
	ProxiedDown int64 `json:"proxiedDown"`
}

func (b *GatewayBucket) Add(o GatewayBucket) {
	b.Up += o.Up
	b.Down += o.Down
	b.DirectUp += o.DirectUp
	b.DirectDown += o.DirectDown
	b.ProxiedUp += o.ProxiedUp
	b.ProxiedDown += o.ProxiedDown
}

// NodeHourKey identifies one node bucket. Ref is "node:N", "relay:N",
// "direct" or "unattributed"; Hour is unix seconds of the UTC hour.
type NodeHourKey struct {
	Ref  string
	Hour int64
}

// NodeBucket is the traffic of one outbound: bytes that exited through it,
// and (relays only) bytes of nodes dialled through it.
type NodeBucket struct {
	Up      int64 `json:"up"`
	Down    int64 `json:"down"`
	HopUp   int64 `json:"hopUp"`
	HopDown int64 `json:"hopDown"`
}

func (b *NodeBucket) Add(o NodeBucket) {
	b.Up += o.Up
	b.Down += o.Down
	b.HopUp += o.HopUp
	b.HopDown += o.HopDown
}

// HostBucket is one hour of this host's NIC traffic.
type HostBucket struct {
	Iface string
	RX    int64
	TX    int64
}

// TrafficBatch is one flush of in-memory deltas.
type TrafficBatch struct {
	Gateway map[int64]GatewayBucket
	Nodes   map[NodeHourKey]NodeBucket
	Host    map[int64]HostBucket
}

// Empty reports whether the batch carries no rows.
func (b TrafficBatch) Empty() bool {
	return len(b.Gateway) == 0 && len(b.Nodes) == 0 && len(b.Host) == 0
}

// TrafficState is the counter state matching what has been persisted: the
// sing-box cumulative totals and the host NIC counters at the last flush.
// It lets a restarted switchyard bridge its downtime exactly.
type TrafficState struct {
	GwUp       int64     `json:"gwUp"`
	GwDown     int64     `json:"gwDown"`
	GwOK       bool      `json:"gwOk"`
	HostIface  string    `json:"hostIface"`
	HostBootID string    `json:"hostBootId"`
	HostRx     int64     `json:"hostRx"`
	HostTx     int64     `json:"hostTx"`
	HostOK     bool      `json:"hostOk"`
	At         time.Time `json:"at"`
}

// AddTraffic adds (+=) the batch's deltas in one transaction and, when st
// is non-nil, stores the counter state with them.
func (s *Store) AddTraffic(ctx context.Context, b TrafficBatch, st *TrafficState) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for h, g := range b.Gateway {
			if _, err := tx.ExecContext(ctx, `INSERT INTO gateway_traffic_hourly (hour, up, down, direct_up, direct_down, proxied_up, proxied_down)
				VALUES (?,?,?,?,?,?,?) ON CONFLICT(hour) DO UPDATE SET up=up+excluded.up, down=down+excluded.down,
				direct_up=direct_up+excluded.direct_up, direct_down=direct_down+excluded.direct_down,
				proxied_up=proxied_up+excluded.proxied_up, proxied_down=proxied_down+excluded.proxied_down`,
				h, g.Up, g.Down, g.DirectUp, g.DirectDown, g.ProxiedUp, g.ProxiedDown); err != nil {
				return err
			}
		}
		for k, n := range b.Nodes {
			for _, q := range []struct{ table, col string }{{"node_traffic_hourly", "hour"}, {"node_traffic_daily", "day"}} {
				at := k.Hour
				if q.col == "day" {
					at = dayOf(k.Hour)
				}
				if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %[1]s (ref, %[2]s, up, down, hop_up, hop_down) VALUES (?,?,?,?,?,?)
					ON CONFLICT(ref, %[2]s) DO UPDATE SET up=up+excluded.up, down=down+excluded.down,
					hop_up=hop_up+excluded.hop_up, hop_down=hop_down+excluded.hop_down`, q.table, q.col),
					k.Ref, at, n.Up, n.Down, n.HopUp, n.HopDown); err != nil {
					return err
				}
			}
		}
		for h, x := range b.Host {
			if _, err := tx.ExecContext(ctx, `INSERT INTO host_traffic_hourly (hour, iface, rx, tx) VALUES (?,?,?,?)
				ON CONFLICT(hour) DO UPDATE SET iface=excluded.iface, rx=rx+excluded.rx, tx=tx+excluded.tx`,
				h, x.Iface, x.RX, x.TX); err != nil {
				return err
			}
		}
		if st == nil {
			return nil
		}
		raw, err := json.Marshal(st)
		if err != nil {
			return err
		}
		return kvSetTx(ctx, tx, kvTrafficState, string(raw))
	})
}

// TrafficState returns the saved counter state (false when none).
func (s *Store) TrafficState(ctx context.Context) (TrafficState, bool, error) {
	var st TrafficState
	raw, err := s.kvGet(ctx, kvTrafficState)
	if err != nil || raw == "" {
		return st, false, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return TrafficState{}, false, nil // unreadable state = none
	}
	return st, true, nil
}

// ClearTrafficState forgets the counter state (a restored database carries
// the counters of the machine it came from: the next sample then only sets
// a baseline instead of bridging from foreign counters).
func (s *Store) ClearTrafficState(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM kv WHERE key = ?`, kvTrafficState)
		return err
	})
}

// GatewayTrafficPoint is one bucket of the gateway series.
type GatewayTrafficPoint struct {
	At time.Time `json:"at"`
	GatewayBucket
}

// GatewayTraffic returns the gateway buckets in [from, to); step 86400
// sums the hourly rows by UTC day.
func (s *Store) GatewayTraffic(ctx context.Context, from, to time.Time, step int64) ([]GatewayTrafficPoint, error) {
	step = normStep(step)
	rows, err := s.db.QueryContext(ctx, `SELECT hour / ? * ?, SUM(up), SUM(down), SUM(direct_up), SUM(direct_down), SUM(proxied_up), SUM(proxied_down)
		FROM gateway_traffic_hourly WHERE hour >= ? AND hour < ? GROUP BY 1 ORDER BY 1`, step, step, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GatewayTrafficPoint{}
	for rows.Next() {
		var p GatewayTrafficPoint
		var at int64
		if err := rows.Scan(&at, &p.Up, &p.Down, &p.DirectUp, &p.DirectDown, &p.ProxiedUp, &p.ProxiedDown); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// GatewayTrafficSince sums the gateway buckets from the hour of since on.
func (s *Store) GatewayTrafficSince(ctx context.Context, since time.Time) (GatewayBucket, error) {
	var b GatewayBucket
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(up),0), COALESCE(SUM(down),0), COALESCE(SUM(direct_up),0), COALESCE(SUM(direct_down),0),
		COALESCE(SUM(proxied_up),0), COALESCE(SUM(proxied_down),0) FROM gateway_traffic_hourly WHERE hour >= ?`, since.Unix()/3600*3600).
		Scan(&b.Up, &b.Down, &b.DirectUp, &b.DirectDown, &b.ProxiedUp, &b.ProxiedDown)
	return b, err
}

// nodeHourlyKept is how long node_traffic_hourly rows are kept.
const nodeHourlyKept = 35 * 24 * time.Hour

// NodeTrafficTotals sums each ref's traffic in [from, to): from the hourly
// table when from is within its retention, else from the daily table.
func (s *Store) NodeTrafficTotals(ctx context.Context, from, to time.Time) (map[string]NodeBucket, error) {
	table, col := "node_traffic_hourly", "hour"
	if from.Before(now().Add(-nodeHourlyKept)) {
		table, col = "node_traffic_daily", "day"
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT ref, SUM(up), SUM(down), SUM(hop_up), SUM(hop_down) FROM %[1]s
		WHERE %[2]s >= ? AND %[2]s < ? GROUP BY ref`, table, col), from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NodeBucket{}
	for rows.Next() {
		var ref string
		var b NodeBucket
		if err := rows.Scan(&ref, &b.Up, &b.Down, &b.HopUp, &b.HopDown); err != nil {
			return nil, err
		}
		out[ref] = b
	}
	return out, rows.Err()
}

// NodeTrafficPoint is one bucket of a node's series.
type NodeTrafficPoint struct {
	At time.Time `json:"at"`
	NodeBucket
}

// NodeTrafficSeries returns ref's buckets in [from, to). step 86400 reads
// the daily table, else the hourly one.
func (s *Store) NodeTrafficSeries(ctx context.Context, ref string, from, to time.Time, step int64) ([]NodeTrafficPoint, error) {
	table, col := "node_traffic_hourly", "hour"
	if normStep(step) >= 86400 {
		table, col = "node_traffic_daily", "day"
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT %[2]s, up, down, hop_up, hop_down FROM %[1]s
		WHERE ref = ? AND %[2]s >= ? AND %[2]s < ? ORDER BY %[2]s`, table, col), ref, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeTrafficPoint{}
	for rows.Next() {
		var p NodeTrafficPoint
		var at int64
		if err := rows.Scan(&at, &p.Up, &p.Down, &p.HopUp, &p.HopDown); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// HostTrafficPoint is one bucket of this host's NIC series.
type HostTrafficPoint struct {
	At time.Time `json:"at"`
	RX int64     `json:"rx"`
	TX int64     `json:"tx"`
}

// HostTraffic returns this host's NIC buckets in [from, to); step 86400
// sums by UTC day.
func (s *Store) HostTraffic(ctx context.Context, from, to time.Time, step int64) ([]HostTrafficPoint, error) {
	step = normStep(step)
	rows, err := s.db.QueryContext(ctx, `SELECT hour / ? * ?, SUM(rx), SUM(tx) FROM host_traffic_hourly
		WHERE hour >= ? AND hour < ? GROUP BY 1 ORDER BY 1`, step, step, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostTrafficPoint{}
	for rows.Next() {
		var p HostTrafficPoint
		var at int64
		if err := rows.Scan(&at, &p.RX, &p.TX); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// HostTrafficSince sums this host's NIC traffic from the hour of since on.
func (s *Store) HostTrafficSince(ctx context.Context, since time.Time) (rx, tx int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(rx),0), COALESCE(SUM(tx),0) FROM host_traffic_hourly WHERE hour >= ?`,
		since.Unix()/3600*3600).Scan(&rx, &tx)
	return rx, tx, err
}

func normStep(step int64) int64 {
	if step >= 86400 {
		return 86400
	}
	return 3600
}

// HostTrafficSettings are the quota settings of this host's own NIC.
type HostTrafficSettings struct {
	Iface        string `json:"iface"` // "" = auto (default-route / LAN interface)
	QuotaGB      int    `json:"quotaGb"`
	TrafficMode  string `json:"trafficMode"`
	WarnPercents []int  `json:"warnPercents"`
	ResetDay     int    `json:"resetDay"`
}

// DefaultHostTrafficSettings: auto interface, no quota, both directions.
func DefaultHostTrafficSettings() HostTrafficSettings {
	return HostTrafficSettings{TrafficMode: TrafficModeBoth, WarnPercents: DefaultWarnPercents(), ResetDay: 1}
}

// HostTrafficSettings returns the saved settings with defaults applied.
func (s *Store) HostTrafficSettings(ctx context.Context) (HostTrafficSettings, error) {
	d := DefaultHostTrafficSettings()
	raw, err := s.kvGet(ctx, kvHostTraffic)
	if err != nil || raw == "" {
		return d, err
	}
	var h HostTrafficSettings
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		return d, nil
	}
	if !ValidTrafficMode(h.TrafficMode) {
		h.TrafficMode = TrafficModeBoth
	}
	if h.WarnPercents == nil {
		h.WarnPercents = DefaultWarnPercents()
	}
	if h.ResetDay < 1 || h.ResetDay > 28 {
		h.ResetDay = 1
	}
	h.QuotaGB = max(h.QuotaGB, 0)
	return h, nil
}

// SetHostTrafficSettings stores the settings (callers validate).
func (s *Store) SetHostTrafficSettings(ctx context.Context, h HostTrafficSettings) error {
	if h.WarnPercents == nil {
		h.WarnPercents = []int{}
	}
	h.WarnPercents = slices.Clone(h.WarnPercents)
	slices.Sort(h.WarnPercents)
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return s.kvSet(ctx, kvHostTraffic, string(raw))
}

// ServerTrafficSplitSince sums {rx, tx} per server since t (hourly table).
func (s *Store) ServerTrafficSplitSince(ctx context.Context, since time.Time) (map[int64][2]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT relay_id, SUM(rx), SUM(tx) FROM server_traffic_hourly WHERE hour >= ? GROUP BY relay_id`, since.Unix()/3600*3600)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][2]int64{}
	for rows.Next() {
		var k, rx, tx int64
		if err := rows.Scan(&k, &rx, &tx); err != nil {
			return nil, err
		}
		out[k] = [2]int64{rx, tx}
	}
	return out, rows.Err()
}

// pruneTraffic drops v0.16 traffic rows past their retention.
func pruneTrafficQueries(n time.Time) []struct {
	sql string
	arg any
} {
	d := n.Add(-400 * 24 * time.Hour).Unix()
	return []struct {
		sql string
		arg any
	}{
		{`DELETE FROM node_traffic_hourly WHERE hour < ?`, n.Add(-nodeHourlyKept).Unix()},
		{`DELETE FROM node_traffic_daily WHERE day < ?`, d},
		{`DELETE FROM gateway_traffic_hourly WHERE hour < ?`, d},
		{`DELETE FROM host_traffic_hourly WHERE hour < ?`, d},
	}
}
