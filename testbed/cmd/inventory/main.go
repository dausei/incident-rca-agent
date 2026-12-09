package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/salikhP/incident-rca-agent/testbed/internal/db"
	"github.com/salikhP/incident-rca-agent/testbed/internal/service"
	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
)

var version = "dev"

const seedStock = 1_000_000

type product struct {
	ProductID  int64  `json:"product_id"`
	Name       string `json:"name"`
	PriceCents int64  `json:"price_cents"`
	Stock      int64  `json:"stock"`
}

type item struct {
	ProductID int64 `json:"product_id"`
	Qty       int64 `json:"qty"`
}

type reservation struct {
	ReservationID int64 `json:"reservation_id"`
	TotalCents    int64 `json:"total_cents"`
}

type app struct {
	db *db.DB
}

func main() {
	s := service.New("inventory", version)
	a := &app{db: s.WithDB(service.Env("DATABASE_URL", "postgres://inventory:inventory@postgres:5432/inventory?sslmode=disable"))}
	s.Reset = a.reset
	s.Handle("GET", "/products/{product_id}", a.getProduct)
	s.Handle("POST", "/reservations", a.reserve)
	if err := s.Run(":" + service.Env("PORT", "8082")); err != nil {
		s.Fatal(err)
	}
}

func (a *app) getProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := service.PathID(w, r, "product_id")
	if !ok {
		return
	}
	var p product
	err := a.db.Run(r.Context(), "select", "products", func(ctx context.Context, c *pgxpool.Conn) error {
		return c.QueryRow(ctx, `SELECT product_id, name, price_cents, stock FROM products WHERE product_id = $1`, id).
			Scan(&p.ProductID, &p.Name, &p.PriceCents, &p.Stock)
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		service.WriteError(w, r, http.StatusNotFound, "not_found", "product not found")
	case err != nil:
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
	default:
		service.WriteJSON(w, http.StatusOK, p)
	}
}

var (
	errNotFound   = errors.New("product not found")
	errOutOfStock = errors.New("out of stock")
)

func (a *app) reserve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []item `json:"items"`
	}
	if !service.DecodeJSON(w, r, &req) {
		return
	}
	items, ok := normalize(req.Items)
	if !ok {
		service.WriteError(w, r, http.StatusBadRequest, "bad_request", "items must be non-empty with positive product_id and qty")
		return
	}
	rid := telemetry.RequestID(r.Context())

	if stored, found, err := a.stored(r.Context(), rid); err != nil {
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
		return
	} else if found {
		service.WriteRaw(w, http.StatusCreated, stored)
		return
	}

	var body []byte
	err := a.db.InTx(r.Context(), func(t *db.Tx) error {
		var res reservation
		// A retry racing the first attempt blocks on the unique key and then reads the committed answer.
		err := t.Run("insert", "reservations", func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO reservations (request_id) VALUES ($1)
				ON CONFLICT (request_id) DO NOTHING RETURNING reservation_id`, rid).Scan(&res.ReservationID)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return t.Run("select", "reservations", func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT response FROM reservations WHERE request_id = $1`, rid).Scan(&body)
			})
		}
		if err != nil {
			return err
		}
		for _, it := range items {
			var price int64
			err := t.Run("update", "products", func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `UPDATE products SET stock = stock - $2
					WHERE product_id = $1 AND stock >= $2 RETURNING price_cents`, it.ProductID, it.Qty).Scan(&price)
			})
			if errors.Is(err, pgx.ErrNoRows) {
				var exists bool
				if err := t.Run("select", "products", func(ctx context.Context, tx pgx.Tx) error {
					return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM products WHERE product_id = $1)`, it.ProductID).Scan(&exists)
				}); err != nil {
					return err
				}
				if exists {
					return errOutOfStock
				}
				return errNotFound
			}
			if err != nil {
				return err
			}
			res.TotalCents += price * it.Qty
		}
		body, _ = json.Marshal(res)
		return t.Run("update", "reservations", func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE reservations SET total_cents = $2, response = $3 WHERE reservation_id = $1`,
				res.ReservationID, res.TotalCents, string(body))
			return err
		})
	})
	switch {
	case errors.Is(err, errNotFound):
		service.WriteError(w, r, http.StatusNotFound, "not_found", "product not found")
	case errors.Is(err, errOutOfStock):
		service.WriteError(w, r, http.StatusConflict, "out_of_stock", "not enough stock")
	case err != nil:
		service.WriteError(w, r, http.StatusInternalServerError, "internal", "internal error")
	default:
		service.WriteRaw(w, http.StatusCreated, body)
	}
}

func (a *app) stored(ctx context.Context, rid string) ([]byte, bool, error) {
	var body []byte
	err := a.db.Run(ctx, "select", "reservations", func(ctx context.Context, c *pgxpool.Conn) error {
		return c.QueryRow(ctx, `SELECT response FROM reservations WHERE request_id = $1`, rid).Scan(&body)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return body, err == nil, err
}

// Merged and sorted so concurrent reservations lock rows in the same order and cannot deadlock.
func normalize(in []item) ([]item, bool) {
	if len(in) == 0 {
		return nil, false
	}
	qty := map[int64]int64{}
	for _, it := range in {
		if it.ProductID <= 0 || it.Qty <= 0 {
			return nil, false
		}
		qty[it.ProductID] += it.Qty
	}
	out := make([]item, 0, len(qty))
	for id, q := range qty {
		out = append(out, item{ProductID: id, Qty: q})
	}
	slices.SortFunc(out, func(a, b item) int { return int(a.ProductID - b.ProductID) })
	return out, true
}

func (a *app) reset(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.db.Admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `TRUNCATE reservations`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE products SET stock = $1 WHERE stock <> $1`, seedStock)
		return err
	})
}
