package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/salikhP/incident-rca-agent/testbed/internal/db"
	"github.com/salikhP/incident-rca-agent/testbed/internal/service"
	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
	"github.com/salikhP/incident-rca-agent/testbed/internal/upstream"
)

var version = "dev"

type item struct {
	ProductID int64 `json:"product_id"`
	Qty       int64 `json:"qty"`
}

type orderRequest struct {
	UserID int64  `json:"user_id"`
	Items  []item `json:"items"`
}

type app struct {
	db        *db.DB
	inventory *upstream.Client
	payments  *upstream.Client
}

func main() {
	s := service.New("orders", version)
	a := &app{
		db:        s.WithDB(service.Env("DATABASE_URL", "postgres://orders:orders@postgres:5432/orders?sslmode=disable")),
		inventory: s.Client("inventory", service.Env("INVENTORY_URL", "http://inventory:8082"), time.Second, 2),
		payments:  s.Client("payments", service.Env("PAYMENTS_URL", "http://payments:8083"), time.Second, 2),
	}
	s.Reset = a.reset
	s.Handle("POST", "/orders", a.create)
	s.Handle("GET", "/orders/{order_id}", a.get)
	if err := s.Run(":" + service.Env("PORT", "8081")); err != nil {
		s.Fatal(err)
	}
}

func valid(req orderRequest) bool {
	if req.UserID <= 0 || len(req.Items) < 1 || len(req.Items) > 3 {
		return false
	}
	for _, it := range req.Items {
		if it.ProductID <= 0 || it.Qty < 1 || it.Qty > 3 {
			return false
		}
	}
	return true
}

func (a *app) create(w http.ResponseWriter, r *http.Request) {
	var req orderRequest
	if !service.DecodeJSON(w, r, &req) {
		return
	}
	if !valid(req) {
		service.WriteError(w, r, http.StatusBadRequest, "bad_request", "need user_id > 0 and 1-3 items with product_id > 0 and qty 1-3")
		return
	}

	body, _ := json.Marshal(map[string]any{"items": req.Items})
	resp, err := a.inventory.Do(r.Context(), "POST", "/reservations", "/reservations", body)
	if service.Relay(w, r, resp, err) {
		return
	}
	var res struct {
		ReservationID int64 `json:"reservation_id"`
		TotalCents    int64 `json:"total_cents"`
	}
	if json.Unmarshal(resp.Body, &res) != nil {
		service.WriteError(w, r, http.StatusBadGateway, "upstream_error", "dependency failed")
		return
	}

	body, _ = json.Marshal(map[string]int64{"user_id": req.UserID, "amount_cents": res.TotalCents})
	resp, err = a.payments.Do(r.Context(), "POST", "/charges", "/charges", body)
	if service.Relay(w, r, resp, err) {
		return
	}
	var charge struct {
		ChargeID int64 `json:"charge_id"`
	}
	if json.Unmarshal(resp.Body, &charge) != nil {
		service.WriteError(w, r, http.StatusBadGateway, "upstream_error", "dependency failed")
		return
	}

	var orderID int64
	err = a.db.InTx(r.Context(), func(t *db.Tx) error {
		err := t.Run("insert", "orders", func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO orders (user_id, status, total_cents, reservation_id, charge_id, request_id)
				VALUES ($1, 'confirmed', $2, $3, $4, $5) RETURNING order_id`,
				req.UserID, res.TotalCents, res.ReservationID, charge.ChargeID, telemetry.RequestID(ctx)).Scan(&orderID)
		})
		if err != nil {
			return err
		}
		for _, it := range req.Items {
			if err := t.Run("insert", "order_items", func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `INSERT INTO order_items (order_id, product_id, qty) VALUES ($1, $2, $3)
					ON CONFLICT (order_id, product_id) DO UPDATE SET qty = order_items.qty + EXCLUDED.qty`,
					orderID, it.ProductID, it.Qty)
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	service.WriteJSON(w, http.StatusCreated, map[string]any{
		"order_id": orderID, "status": "confirmed", "total_cents": res.TotalCents,
	})
}

func (a *app) get(w http.ResponseWriter, r *http.Request) {
	id, ok := service.PathID(w, r, "order_id")
	if !ok {
		return
	}
	var (
		status     string
		totalCents int64
		createdAt  time.Time
	)
	err := a.db.Run(r.Context(), "select", "orders", func(ctx context.Context, c *pgxpool.Conn) error {
		return c.QueryRow(ctx, `SELECT status, total_cents, created_at FROM orders WHERE order_id = $1`, id).
			Scan(&status, &totalCents, &createdAt)
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		service.WriteError(w, r, http.StatusNotFound, "not_found", "order "+strconv.FormatInt(id, 10)+" not found")
	case err != nil:
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
	default:
		service.WriteJSON(w, http.StatusOK, map[string]any{
			"order_id": id, "status": status, "total_cents": totalCents, "created_at": telemetry.FormatTime(createdAt),
		})
	}
}

// Identity sequences are kept, so order ids never repeat across experiments.
func (a *app) reset(ctx context.Context) error {
	_, err := a.db.Admin.Exec(ctx, `TRUNCATE orders, order_items`)
	return err
}
