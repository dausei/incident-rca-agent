package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/salikhP/incident-rca-agent/testbed/internal/db"
	"github.com/salikhP/incident-rca-agent/testbed/internal/service"
	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
)

var version = "dev"

const seedBalance = 1_000_000_000_000

type app struct {
	db *db.DB
}

func main() {
	s := service.New("payments", version)
	a := &app{db: s.WithDB(service.Env("DATABASE_URL", "postgres://payments:payments@postgres:5432/payments?sslmode=disable"))}
	s.Reset = a.reset
	s.Handle("POST", "/charges", a.charge)
	if err := s.Run(":" + service.Env("PORT", "8083")); err != nil {
		s.Fatal(err)
	}
}

var (
	errNoUser   = errors.New("user not found")
	errDeclined = errors.New("payment declined")
)

func (a *app) charge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID      int64 `json:"user_id"`
		AmountCents int64 `json:"amount_cents"`
	}
	if !service.DecodeJSON(w, r, &req) {
		return
	}
	if req.UserID <= 0 || req.AmountCents <= 0 {
		service.WriteError(w, r, http.StatusBadRequest, "bad_request", "user_id and amount_cents must be positive")
		return
	}
	rid := telemetry.RequestID(r.Context())

	var body []byte
	err := a.db.Run(r.Context(), "select", "charges", func(ctx context.Context, c *pgxpool.Conn) error {
		return c.QueryRow(ctx, `SELECT response FROM charges WHERE request_id = $1`, rid).Scan(&body)
	})
	switch {
	case err == nil:
		service.WriteRaw(w, http.StatusCreated, body)
		return
	case !errors.Is(err, pgx.ErrNoRows):
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	err = a.db.InTx(r.Context(), func(t *db.Tx) error {
		var chargeID int64
		// A retry racing the first attempt blocks on the unique key and then reads the committed answer.
		err := t.Run("insert", "charges", func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO charges (request_id, user_id, amount_cents) VALUES ($1, $2, $3)
				ON CONFLICT (request_id) DO NOTHING RETURNING charge_id`, rid, req.UserID, req.AmountCents).Scan(&chargeID)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return t.Run("select", "charges", func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT response FROM charges WHERE request_id = $1`, rid).Scan(&body)
			})
		}
		if err != nil {
			return err
		}
		var charged int64
		if err := t.Run("update", "accounts", func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE accounts SET balance_cents = balance_cents - $2
				WHERE user_id = $1 AND balance_cents >= $2`, req.UserID, req.AmountCents)
			charged = tag.RowsAffected()
			return err
		}); err != nil {
			return err
		}
		if charged == 0 {
			var exists bool
			if err := t.Run("select", "accounts", func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE user_id = $1)`, req.UserID).Scan(&exists)
			}); err != nil {
				return err
			}
			if exists {
				return errDeclined
			}
			return errNoUser
		}
		body, _ = json.Marshal(map[string]int64{"charge_id": chargeID})
		return t.Run("update", "charges", func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE charges SET response = $2 WHERE charge_id = $1`, chargeID, string(body))
			return err
		})
	})
	switch {
	case errors.Is(err, errNoUser):
		service.WriteError(w, r, http.StatusNotFound, "not_found", "user not found")
	case errors.Is(err, errDeclined):
		service.WriteError(w, r, http.StatusPaymentRequired, "payment_declined", "insufficient balance")
	case err != nil:
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
	default:
		service.WriteRaw(w, http.StatusCreated, body)
	}
}

func (a *app) reset(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.db.Admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `TRUNCATE charges`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE accounts SET balance_cents = $1 WHERE balance_cents <> $1`, int64(seedBalance))
		return err
	})
}
