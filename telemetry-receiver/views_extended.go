package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/GameplanePanel/gameplane/telemetryschema"
	"golang.org/x/mod/semver"
)

// ExtendedViews is the extended block (FR-025, FR-026). Every list is
// non-nil, so it encodes as [] and never as null.
type ExtendedViews struct {
	Coverage          float64           `json:"coverage"`
	Installs          InstallCounts     `json:"installs"`
	NewPerDay         []DayCount        `json:"newPerDay"`
	LapsedPerDay      []DayCount        `json:"lapsedPerDay"`
	VersionsByInstall VersionsByInstall `json:"versionsByInstall"`
	VersionTrend      VersionTrend      `json:"versionTrend"`
	Env               EnvViews          `json:"env"`
	Games             []GameShare       `json:"games"`
	Features          []FeatureShare    `json:"features"`
	Tunnels           []ShareRow        `json:"tunnels"`
	Clusters          []ShareRow        `json:"clusters"`
	DB                []ShareRow        `json:"db"`
	Language          []ShareRow        `json:"language"`
}

// InstallCounts are unique installs by recency: activity records last seen
// on or after asOf, asOf-6 and asOf-29.
type InstallCounts struct {
	Active1d  int64 `json:"active1d"`
	Active7d  int64 `json:"active7d"`
	Active30d int64 `json:"active30d"`
}

// VersionsByInstall is version adoption by install (activity records). It
// covers WindowDays = min(range, ACTIVITY_EXPIRY_DAYS) days.
type VersionsByInstall struct {
	WindowDays int              `json:"windowDays"`
	Items      []InstallVersion `json:"items"`
}

// InstallVersion is one version with the number of installs on it.
type InstallVersion struct {
	Label    string `json:"label"`
	Installs int64  `json:"installs"`
}

// VersionTrend is the daily version trend over the range (FR-042).
// NewestRelease is the highest semver version reported by any install in the
// range, pre-releases included (OD-7, OD-10), or "" when none is semver.
type VersionTrend struct {
	NewestRelease string            `json:"newestRelease"`
	Days          []VersionTrendDay `json:"days"`
}

// VersionTrendDay is one day of the version trend.
type VersionTrendDay struct {
	Day        string `json:"day"`
	Upgraded   int64  `json:"upgraded"`
	Downgraded int64  `json:"downgraded"`
	Unordered  int64  `json:"unordered"`
	Stale      int64  `json:"stale"`
}

// EnvViews are the environment shares.
type EnvViews struct {
	K8s        []ShareRow `json:"k8s"`
	Distro     []ShareRow `json:"distro"`
	Arch       []ShareRow `json:"arch"`
	Nodes      []ShareRow `json:"nodes"`
	Deployment []ShareRow `json:"deployment"`
}

// buildExtended computes the extended block over [from, to], the rangeDays
// ending on today (in progress). basicReports is the sum of daily_basic
// reports over the same range. It returns nil when the range has no extended
// reports.
func buildExtended(ctx context.Context, st *store, rangeDays int, from, to string, basicReports int64) (*ExtendedViews, error) {
	var extReports, extDays int64
	if err := st.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(ext_reports), 0), COUNT(CASE WHEN ext_reports > 0 THEN 1 END)
		 FROM daily_ext WHERE day >= ? AND day <= ?`, from, to).Scan(&extReports, &extDays); err != nil {
		return nil, fmt.Errorf("query daily_ext totals: %w", err)
	}
	if extReports == 0 {
		return nil, nil
	}
	asOf, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return nil, fmt.Errorf("parse asOf %q: %w", to, err)
	}
	e := &ExtendedViews{}
	if basicReports > 0 {
		e.Coverage = float64(extReports) / float64(basicReports)
	}
	if e.Installs, err = queryInstallCounts(ctx, st.db, asOf); err != nil {
		return nil, err
	}
	if e.NewPerDay, e.LapsedPerDay, err = queryNewLapsed(ctx, st.db, asOf, rangeDays); err != nil {
		return nil, err
	}
	window := rangeDays
	if x := st.activityExpiryDays; x > 0 && x < window {
		window = x
	}
	e.VersionsByInstall.WindowDays = window
	if e.VersionsByInstall.Items, err = queryInstallVersions(ctx, st.db, dayString(asOf.AddDate(0, 0, 1-window))); err != nil {
		return nil, err
	}
	if e.VersionTrend, err = queryVersionTrend(ctx, st.db, asOf, rangeDays); err != nil {
		return nil, err
	}
	dims, err := queryDims(ctx, st.db, from, to, extReports)
	if err != nil {
		return nil, err
	}
	e.Env = EnvViews{
		K8s:        foldTopShares(dims[dimK8s], topVersions),
		Distro:     sortedShares(dims[dimDistro], nil),
		Arch:       sortedShares(dims[dimArch], nil),
		Nodes:      sortedShares(dims[dimNodes], telemetryschema.NodeBands),
		Deployment: sortedShares(dims[dimDeployment], nil),
	}
	e.Tunnels = sortedShares(dims[dimTunnel], nil)
	e.Clusters = sortedShares(dims[dimClusters], telemetryschema.ClusterBands)
	e.DB = sortedShares(dims[dimDB], nil)
	e.Language = sortedShares(dims[dimLanguage], nil)
	featureShares := make(map[string]float64, len(featureNames))
	for _, r := range dims[dimFeature] {
		featureShares[r.Label] = r.Share
	}
	e.Features = make([]FeatureShare, 0, len(featureNames))
	for _, f := range featureNames {
		e.Features = append(e.Features, FeatureShare{Feature: f, Share: featureShares[f]})
	}
	if e.Games, err = queryGames(ctx, st.db, from, to, extReports, extDays); err != nil {
		return nil, err
	}
	return e, nil
}

// queryInstallCounts counts unique installs by recency from the activity
// records (data-model.md, Unique active installs).
func queryInstallCounts(ctx context.Context, db *sql.DB, asOf time.Time) (InstallCounts, error) {
	d1, d7, d30 := dayString(asOf), dayString(asOf.AddDate(0, 0, -6)), dayString(asOf.AddDate(0, 0, -29))
	var c InstallCounts
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(CASE WHEN last_seen >= ? THEN 1 END), COUNT(CASE WHEN last_seen >= ? THEN 1 END), COUNT(*)
		 FROM activity WHERE last_seen >= ?`, d1, d7, d30).Scan(&c.Active1d, &c.Active7d, &c.Active30d); err != nil {
		return InstallCounts{}, fmt.Errorf("query activity counts: %w", err)
	}
	return c, nil
}

// queryNewLapsed returns the dense new and lapsed install series over the
// rangeDays ending on asOf.
func queryNewLapsed(ctx context.Context, db *sql.DB, asOf time.Time, rangeDays int) ([]DayCount, []DayCount, error) {
	from := asOf.AddDate(0, 0, 1-rangeDays)
	rows, err := db.QueryContext(ctx,
		`SELECT day, new_installs, lapsed_installs FROM daily_ext WHERE day >= ? AND day <= ?`,
		dayString(from), dayString(asOf))
	if err != nil {
		return nil, nil, fmt.Errorf("query daily_ext series: %w", err)
	}
	defer func() { _ = rows.Close() }()
	newBy, lapsedBy := make(map[string]int64), make(map[string]int64)
	for rows.Next() {
		var day string
		var n, l int64
		if err := rows.Scan(&day, &n, &l); err != nil {
			return nil, nil, fmt.Errorf("scan daily_ext series: %w", err)
		}
		newBy[day], lapsedBy[day] = n, l
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("read daily_ext series: %w", err)
	}
	newPer, lapsedPer := make([]DayCount, 0, rangeDays), make([]DayCount, 0, rangeDays)
	for i := range rangeDays {
		day := dayString(from.AddDate(0, 0, i))
		newPer = append(newPer, DayCount{Day: day, Count: newBy[day]})
		lapsedPer = append(lapsedPer, DayCount{Day: day, Count: lapsedBy[day]})
	}
	return newPer, lapsedPer, nil
}

// queryVersionTrend returns the dense daily version trend over the rangeDays
// ending on asOf (FR-042, data-model § Derived views). Changes come from
// daily_version_change. Stale counts, per day, the installs on a semver
// version lower than the newest semver version seen in the range; versions
// that aren't semver are never stale (OD-8).
func queryVersionTrend(ctx context.Context, db *sql.DB, asOf time.Time, rangeDays int) (VersionTrend, error) {
	from := asOf.AddDate(0, 0, 1-rangeDays)
	fromDay, toDay := dayString(from), dayString(asOf)
	t := VersionTrend{Days: make([]VersionTrendDay, 0, rangeDays)}

	type dayVersion struct {
		day, version string
		installs     int64
	}
	var installs []dayVersion
	rows, err := db.QueryContext(ctx,
		`SELECT day, version, installs FROM daily_install_version WHERE day >= ? AND day <= ?`, fromDay, toDay)
	if err != nil {
		return VersionTrend{}, fmt.Errorf("query daily_install_version: %w", err)
	}
	defer func() { _ = rows.Close() }()
	newest := ""
	for rows.Next() {
		var dv dayVersion
		if err := rows.Scan(&dv.day, &dv.version, &dv.installs); err != nil {
			return VersionTrend{}, fmt.Errorf("scan daily_install_version: %w", err)
		}
		installs = append(installs, dv)
		if v, ok := canonicalSemver(dv.version); ok && (newest == "" || semver.Compare(v, newest) > 0) {
			newest = v
		}
	}
	if err := rows.Err(); err != nil {
		return VersionTrend{}, fmt.Errorf("read daily_install_version: %w", err)
	}
	stale := make(map[string]int64)
	for _, dv := range installs {
		if v, ok := canonicalSemver(dv.version); ok && semver.Compare(v, newest) < 0 {
			stale[dv.day] += dv.installs
		}
	}
	t.NewestRelease = newest

	changes := make(map[string]map[string]int64)
	crows, err := db.QueryContext(ctx,
		`SELECT day, kind, installs FROM daily_version_change WHERE day >= ? AND day <= ?`, fromDay, toDay)
	if err != nil {
		return VersionTrend{}, fmt.Errorf("query daily_version_change: %w", err)
	}
	defer func() { _ = crows.Close() }()
	for crows.Next() {
		var day, kind string
		var n int64
		if err := crows.Scan(&day, &kind, &n); err != nil {
			return VersionTrend{}, fmt.Errorf("scan daily_version_change: %w", err)
		}
		if changes[day] == nil {
			changes[day] = make(map[string]int64)
		}
		changes[day][kind] = n
	}
	if err := crows.Err(); err != nil {
		return VersionTrend{}, fmt.Errorf("read daily_version_change: %w", err)
	}

	for i := range rangeDays {
		day := dayString(from.AddDate(0, 0, i))
		c := changes[day]
		t.Days = append(t.Days, VersionTrendDay{
			Day:        day,
			Upgraded:   c[changeUpgraded],
			Downgraded: c[changeDowngraded],
			Unordered:  c[changeUnordered],
			Stale:      stale[day],
		})
	}
	return t, nil
}

// queryInstallVersions counts installs per last reported version among the
// activity records last seen on or after sinceDay: the top topVersions, then
// Other and Invalid (left out when empty).
func queryInstallVersions(ctx context.Context, db *sql.DB, sinceDay string) ([]InstallVersion, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT last_version, COUNT(*) FROM activity WHERE last_seen >= ? GROUP BY last_version`, sinceDay)
	if err != nil {
		return nil, fmt.Errorf("query activity versions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var named []InstallVersion
	var other, invalid int64
	for rows.Next() {
		var version string
		var n int64
		if err := rows.Scan(&version, &n); err != nil {
			return nil, fmt.Errorf("scan activity versions: %w", err)
		}
		switch version {
		case versionInvalidStore:
			invalid += n
		case versionOtherStored:
			other += n
		default:
			named = append(named, InstallVersion{Label: version, Installs: n})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read activity versions: %w", err)
	}
	sort.Slice(named, func(i, j int) bool {
		if named[i].Installs != named[j].Installs {
			return named[i].Installs > named[j].Installs
		}
		return named[i].Label < named[j].Label
	})
	if len(named) > topVersions {
		for _, r := range named[topVersions:] {
			other += r.Installs
		}
		named = named[:topVersions]
	}
	out := append([]InstallVersion{}, named...)
	if other > 0 {
		out = append(out, InstallVersion{Label: versionOtherLabel, Installs: other})
	}
	if invalid > 0 {
		out = append(out, InstallVersion{Label: versionInvalidLabel, Installs: invalid})
	}
	return out, nil
}

// queryDims sums daily_dim over [from, to] and returns each dimension's rows
// as shares of extReports (install-day weighted, research R4).
func queryDims(ctx context.Context, db *sql.DB, from, to string, extReports int64) (map[string][]ShareRow, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT dim, value, SUM(installs) FROM daily_dim WHERE day >= ? AND day <= ? GROUP BY dim, value`, from, to)
	if err != nil {
		return nil, fmt.Errorf("query daily_dim: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string][]ShareRow)
	for rows.Next() {
		var dim, value string
		var n int64
		if err := rows.Scan(&dim, &value, &n); err != nil {
			return nil, fmt.Errorf("scan daily_dim: %w", err)
		}
		out[dim] = append(out[dim], ShareRow{Label: value, Share: float64(n) / float64(extReports)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read daily_dim: %w", err)
	}
	return out, nil
}
