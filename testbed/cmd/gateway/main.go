package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/salikhP/incident-rca-agent/testbed/internal/service"
	"github.com/salikhP/incident-rca-agent/testbed/internal/upstream"
)

var version = "dev"

type app struct {
	inventory *upstream.Client
	orders    *upstream.Client
}

func main() {
	s := service.New("gateway", version)
	a := &app{
		inventory: s.Client("inventory", service.Env("INVENTORY_URL", "http://inventory:8082"), time.Second, 2),
		orders:    s.Client("orders", service.Env("ORDERS_URL", "http://orders:8081"), 5*time.Second, 1),
	}
	s.Handle("GET", "/api/products/{product_id}", a.getProduct)
	s.Handle("POST", "/api/orders", a.createOrder)
	s.Handle("GET", "/api/orders/{order_id}", a.getOrder)
	if err := s.Run(":" + service.Env("PORT", "8080")); err != nil {
		s.Fatal(err)
	}
}

func (a *app) getProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := service.PathID(w, r, "product_id")
	if !ok {
		return
	}
	resp, err := a.inventory.Do(r.Context(), "GET", "/products/{product_id}", "/products/"+strconv.FormatInt(id, 10), nil)
	if service.Relay(w, r, resp, err) {
		return
	}
	service.WriteRaw(w, http.StatusOK, resp.Body)
}

func (a *app) createOrder(w http.ResponseWriter, r *http.Request) {
	var body json.RawMessage
	if !service.DecodeJSON(w, r, &body) {
		return
	}
	resp, err := a.orders.Do(r.Context(), "POST", "/orders", "/orders", body)
	if service.Relay(w, r, resp, err) {
		return
	}
	service.WriteRaw(w, http.StatusCreated, resp.Body)
}

func (a *app) getOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := service.PathID(w, r, "order_id")
	if !ok {
		return
	}
	resp, err := a.orders.Do(r.Context(), "GET", "/orders/{order_id}", "/orders/"+strconv.FormatInt(id, 10), nil)
	if service.Relay(w, r, resp, err) {
		return
	}
	service.WriteRaw(w, http.StatusOK, resp.Body)
}
