package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// recordOutcome runs only after fencing a running attempt. Never count trials,
// stale reports or uncommitted validation results. An empty kind is success.
func recordOutcome(tx *sql.Tx, now, jobID int64, worker, kind string) error {
	switch kind {
	case "oom":
		return trip(tx, now, "worker", worker, kind, "Worker cgroup reported an out-of-memory kill")
	case "storage":
		return trip(tx, now, "worker", worker, kind, "Worker lost storage or exceeded a storage limit")
	case "processor", "expired":
		var failures int
		if err := tx.QueryRow(`INSERT INTO safety_counters(scope,subject,failures) VALUES('worker',?,1)
			ON CONFLICT(scope,subject) DO UPDATE SET failures=failures+1 RETURNING failures`, worker).Scan(&failures); err != nil {
			return err
		}
		settings, err := safety(tx)
		if err != nil || failures < settings.FailureLimit {
			return err
		}
		return trip(tx, now, "worker", worker, kind, fmt.Sprintf("%d consecutive processor failures or expired leases", failures))
	case "":
		if _, err := tx.Exec(`DELETE FROM safety_counters WHERE scope='worker' AND subject=?`, worker); err != nil {
			return err
		}
	case "validation":
		// Only coordinator validation outcomes enter the version's window.
	default:
		return nil
	}

	// One character per committed decision, oldest first. Keep the rolling
	// denominator across successes even when resetting the consecutive count.
	decision := "0"
	if kind == "validation" {
		decision = "1"
	}
	var subject, window string
	var failures int
	if err := tx.QueryRow(`INSERT INTO safety_counters(scope,subject,failures,window)
		SELECT 'workflow',workflow_id||':'||version,?,? FROM jobs WHERE id=?
		ON CONFLICT(scope,subject) DO UPDATE SET
			failures=CASE WHEN excluded.failures=0 THEN 0 ELSE failures+1 END,
			window=substr(safety_counters.window||excluded.window,-20)
		RETURNING subject,failures,window`, kind == "validation", decision, jobID).Scan(&subject, &failures, &window); err != nil {
		return err
	}
	if failures == 0 && len(window) < 20 {
		return nil
	}
	settings, err := safety(tx)
	if err != nil {
		return err
	}
	if failures >= settings.FailureLimit {
		return trip(tx, now, "workflow", subject, "validation", fmt.Sprintf("%d consecutive validation rejections", failures))
	}
	if rejected := strings.Count(window, "1"); len(window) == 20 && rejected*100 >= settings.RejectionPercent*20 {
		return trip(tx, now, "workflow", subject, "validation", fmt.Sprintf("%d of the last 20 validation attempts rejected", rejected))
	}
	return nil
}
