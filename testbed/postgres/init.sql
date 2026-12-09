-- One database and owner role per service; runs once on an empty data directory.
CREATE ROLE inventory LOGIN PASSWORD 'inventory';
CREATE ROLE orders LOGIN PASSWORD 'orders';
CREATE ROLE payments LOGIN PASSWORD 'payments';
CREATE DATABASE inventory OWNER inventory;
CREATE DATABASE orders OWNER orders;
CREATE DATABASE payments OWNER payments;

\connect inventory
SET ROLE inventory;
CREATE TABLE products (
    product_id  bigint PRIMARY KEY,
    name        text   NOT NULL,
    price_cents bigint NOT NULL,
    stock       bigint NOT NULL CHECK (stock >= 0)
);
CREATE TABLE reservations (
    reservation_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id     text        NOT NULL UNIQUE,
    total_cents    bigint,
    response       text,
    created_at     timestamptz NOT NULL DEFAULT now()
);
INSERT INTO products (product_id, name, price_cents, stock)
SELECT g, 'Product ' || g, 100 + (g * 7919) % 99901, 1000000
FROM generate_series(1, 1000) AS g;

\connect payments
SET ROLE payments;
CREATE TABLE accounts (
    user_id       bigint PRIMARY KEY,
    balance_cents bigint NOT NULL CHECK (balance_cents >= 0)
);
CREATE TABLE charges (
    charge_id    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id   text        NOT NULL UNIQUE,
    user_id      bigint      NOT NULL,
    amount_cents bigint      NOT NULL,
    response     text,
    created_at   timestamptz NOT NULL DEFAULT now()
);
INSERT INTO accounts (user_id, balance_cents)
SELECT g, 1000000000000 FROM generate_series(1, 500) AS g;

\connect orders
SET ROLE orders;
CREATE TABLE orders (
    order_id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id        bigint      NOT NULL,
    status         text        NOT NULL,
    total_cents    bigint      NOT NULL,
    reservation_id bigint      NOT NULL,
    charge_id      bigint      NOT NULL,
    request_id     text        NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE order_items (
    order_id   bigint NOT NULL,
    product_id bigint NOT NULL,
    qty        int    NOT NULL,
    PRIMARY KEY (order_id, product_id)
);
