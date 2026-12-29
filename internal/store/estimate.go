package store

import (
	"math"
	"slices"
)

// Estimate covers only outstanding full-file projections with comparable
// history. Negative savings are intentional (for example, added stereo mixes).
type Estimate struct {
	Covered      int    `json:"covered"`
	ElapsedMS    *int64 `json:"elapsedMs,omitempty"`
	SavingsBytes *int64 `json:"savingsBytes,omitempty"`
}

type mediaTier struct {
	codec, dynamicRange string
	height              int
}

type observations struct {
	elapsed, ratio []float64
}

func median(values []float64) float64 {
	slices.Sort(values)
	n := len(values)
	return (values[(n-1)/2] + values[n/2]) / 2
}

const mediaFields = `json_extract(metadata,'$."media.videoCodec"') AS codec,
	json_extract(metadata,'$."media.dynamicRange"') AS dynamic_range,
	CASE WHEN CAST(json_extract(metadata,'$."media.height"') AS INTEGER)>1080 THEN 3
		WHEN CAST(json_extract(metadata,'$."media.height"') AS INTEGER)>720 THEN 2
		WHEN CAST(json_extract(metadata,'$."media.height"') AS INTEGER)>0 THEN 1 END AS tier,
	CAST(json_extract(metadata,'$."media.duration"') AS REAL) AS duration`

const measuredMedia = `codec<>'' AND dynamic_range<>'' AND tier IS NOT NULL AND duration>0 AND bytes>0`

func (s *Store) estimate(a Analysis) (Estimate, error) {
	var result Estimate
	// Use only the successful attempt's time. The latest eligible revision
	// contributes once, even if the same file was queued repeatedly.
	rows, err := s.db.Query(`WITH history AS (
		SELECT j.file_id,j.finished,j.id,`+mediaFields+`,CAST(json_extract(metadata,'$."file.size"') AS INTEGER) AS bytes,
		t.finished-t.started AS elapsed,(SELECT sum(size) FROM artifacts WHERE job_id=j.id) AS output
		FROM jobs j JOIN attempts t ON t.job_id=j.id AND t.status='succeeded'
		JOIN attempt_reports r ON r.attempt_id=t.id AND NOT r.sampled
		WHERE j.workflow_id=? AND j.version=? AND j.status='succeeded'
	), ranked AS (
		SELECT *,row_number() OVER (PARTITION BY file_id ORDER BY finished DESC,id DESC) AS rank
		FROM history WHERE `+measuredMedia+` AND elapsed>0 AND output>0
	) SELECT codec,dynamic_range,tier,elapsed/duration,1.0*output/bytes FROM ranked WHERE rank=1`, a.WorkflowID, a.Version)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	groups := make(map[mediaTier]*observations)
	for rows.Next() {
		var key mediaTier
		var elapsed, ratio float64
		if err := rows.Scan(&key.codec, &key.dynamicRange, &key.height, &elapsed, &ratio); err != nil {
			return result, err
		}
		g := groups[key]
		if g == nil {
			g = new(observations)
			groups[key] = g
		}
		g.elapsed = append(g.elapsed, elapsed)
		g.ratio = append(g.ratio, ratio)
	}
	if err := rows.Err(); err != nil || len(groups) == 0 {
		return result, err
	}
	rows, err = s.db.Query(`WITH remaining AS (
		SELECT `+mediaFields+`,i.size AS bytes FROM analysis_items i
		JOIN analyses a ON a.id=i.analysis_id JOIN files f ON f.id=i.file_id AND `+sourceCurrent+`
		WHERE i.analysis_id=? AND i.category IN ('tracks','encode','remux') AND NOT i.excluded
		AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.file_id=i.file_id AND j.revision=i.revision
			AND j.workflow_id=a.workflow_id AND j.version=a.version)
	) SELECT codec,dynamic_range,tier,count(*),sum(duration),sum(bytes) FROM remaining
	WHERE `+measuredMedia+` GROUP BY codec,dynamic_range,tier`, a.ID)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	var elapsed, savings float64
	for rows.Next() {
		var key mediaTier
		var count int
		var duration, bytes float64
		if err := rows.Scan(&key.codec, &key.dynamicRange, &key.height, &count, &duration, &bytes); err != nil {
			return result, err
		}
		g := groups[key]
		if g == nil || len(g.elapsed) < 3 {
			continue
		}
		result.Covered += count
		elapsed += duration * median(g.elapsed)
		savings += bytes * (1 - median(g.ratio))
	}
	if result.Covered > 0 && elapsed < math.MaxInt64 && math.Abs(savings) < math.MaxInt64 {
		ms, b := int64(math.Round(elapsed)), int64(math.Round(savings))
		result.ElapsedMS, result.SavingsBytes = &ms, &b
	} else {
		result.Covered = 0
	}
	return result, rows.Err()
}
