package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/savings-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/savings-service/migrations"
)

func TestScheduleRequestsRetention(t *testing.T) {
	pool := pgtest.NewDB(t, migrations.FS, ".")
	ctx := context.Background()
	now := time.Date(2031, 6, 30, 12, 0, 0, 0, time.UTC) // fake clock

	// Box 1 has a live schedule (R$ 50 on day 5) and an old key; box 2 has
	// keys of different ages and no schedule.
	const box1, box2 = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	for _, b := range [][2]string{{box1, "a"}, {box2, "b"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO boxes (id, idempotency_key, account_id, name, status, last_accrued, created_at)
			VALUES ($1, $2, gen_random_uuid(), 'caixa', 'ACTIVE', '2031-01-01', '2031-01-01')`, b[0], b[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE boxes SET schedule_amount = 5000, schedule_day = 5, schedule_next = '2031-07-05' WHERE id = $1`, box1); err != nil {
		t.Fatal(err)
	}
	keys := []struct {
		box, key string
		age      time.Duration
	}{
		{box1, "old-1", 90 * 24 * time.Hour}, // gone
		{box2, "old-2", 31 * 24 * time.Hour}, // gone
		{box2, "edge", 30*24*time.Hour - time.Minute},
		{box2, "new", time.Hour},
	}
	for _, k := range keys {
		if _, err := pool.Exec(ctx, `INSERT INTO schedule_requests (box_id, idempotency_key, fingerprint, created_at) VALUES ($1, $2, 'fp', $3)`,
			k.box, k.key, now.Add(-k.age)); err != nil {
			t.Fatal(err)
		}
	}

	rule, err := pgstore.ScheduleRequestsRetention(pgstore.DefaultScheduleRequestsRetention)
	if err != nil {
		t.Fatal(err)
	}
	n, err := pg.ApplyRetentionAt(ctx, pool, []pg.RetentionRule{rule}, now)
	if err != nil || n["schedule_requests"] != 2 {
		t.Fatalf("deleted = %v, %v", n, err)
	}
	var left []string
	rows, _ := pool.Query(ctx, `SELECT idempotency_key FROM schedule_requests ORDER BY idempotency_key`)
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		left = append(left, k)
	}
	if len(left) != 2 || left[0] != "edge" || left[1] != "new" {
		t.Fatalf("keys left = %v", left)
	}

	// The live schedule is untouched, and so are the boxes.
	var amount int64
	var day int
	var next time.Time
	if err := pool.QueryRow(ctx, `SELECT schedule_amount, schedule_day, schedule_next FROM boxes WHERE id = $1`, box1).Scan(&amount, &day, &next); err != nil ||
		amount != 5000 || day != 5 || next.Format("2006-01-02") != "2031-07-05" {
		t.Fatalf("schedule = %d, %d, %v, %v", amount, day, next, err)
	}
	var boxes int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM boxes`).Scan(&boxes)
	if boxes != 2 {
		t.Fatalf("boxes = %d", boxes)
	}

	// A later run with the same clock deletes nothing more; a month later the rest goes.
	if n, _ := pg.ApplyRetentionAt(ctx, pool, []pg.RetentionRule{rule}, now); n["schedule_requests"] != 0 {
		t.Fatalf("second run deleted %v", n)
	}
	if n, _ := pg.ApplyRetentionAt(ctx, pool, []pg.RetentionRule{rule}, now.Add(31*24*time.Hour)); n["schedule_requests"] != 2 {
		t.Fatalf("a month later deleted %v", n)
	}
}

func TestScheduleRequestsRetentionRefusesTooShort(t *testing.T) {
	for _, keep := range []time.Duration{0, -time.Hour, time.Hour, 23 * time.Hour} {
		if _, err := pgstore.ScheduleRequestsRetention(keep); err == nil {
			t.Errorf("keep %s: expected an error", keep)
		}
	}
	if _, err := pgstore.ScheduleRequestsRetention(pgstore.MinScheduleRequestsRetention); err != nil {
		t.Fatal(err)
	}
}
