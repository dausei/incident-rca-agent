#!/usr/bin/env bash
# Pilot readiness check for a running stack: reset, faults, crash, cascade, log format, blindness.
# Needs curl, jq, docker. Leaves the stack reset and without faults.
set -u

HOST=${HOST:-localhost}
declare -A PORT=([gateway]=8080 [orders]=8081 [inventory]=8082 [payments]=8083)
SERVICES=(gateway orders inventory payments)
GW="http://$HOST:8080"
RUN="smoke-$$"
SINCE=$(date -u +%Y-%m-%dT%H:%M:%SZ)
PASS=0
FAIL=0

ok() { PASS=$((PASS + 1)); printf '  ok    %s\n' "$*"; }
bad() { FAIL=$((FAIL + 1)); printf '  FAIL  %s\n' "$*"; }
check() { local name=$1; shift; if "$@"; then ok "$name"; else bad "$name"; fi; }
url() { echo "http://$HOST:${PORT[$1]}"; }
status() { curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$@"; }
order() { curl -s --max-time 10 -w '\n%{http_code} %{time_total}' -X POST "$GW/api/orders" \
	-H 'Content-Type: application/json' -d '{"user_id":1,"items":[{"product_id":1,"qty":1}]}'; }
product() { curl -s --max-time 10 -w '\n%{http_code} %{time_total}' "$GW/api/products/1"; }
code_of() { tail -n1 <<<"$1" | cut -d' ' -f1; }
time_of() { tail -n1 <<<"$1" | cut -d' ' -f2; }
err_of() { head -n1 <<<"$1" | jq -r '.error.code // empty' 2>/dev/null; }
ge() { awk -v a="$1" -v b="$2" 'BEGIN { exit !(a >= b) }'; }

fault() { # service id type params duration
	curl -s -o /dev/null -w '%{http_code}' -X POST "$(url "$1")/internal/faults" -H 'Content-Type: application/json' \
		-d "{\"fault_id\":\"$2\",\"type\":\"$3\",\"params\":$4,\"duration_s\":${5:-60}}"
}
unfault() { status -X DELETE "$(url "$1")/internal/faults/$2"; }
faults_count() { curl -s "$(url "$1")/internal/faults" | jq 'length'; }
metric() { curl -s "$(url "$1")/metrics" | awk -v m="$2" '$1 == m { print $2 }'; }

wait_ready() { # timeout_s services...
	local deadline=$(($(date +%s) + $1)); shift
	for s in "$@"; do
		until [ "$(status "$(url "$s")/health/ready")" = 200 ]; do
			[ "$(date +%s)" -ge "$deadline" ] && return 1
			sleep 0.5
		done
	done
}

echo "== reset and readiness"
for s in "${SERVICES[@]}"; do
	r=$(curl -s -o /dev/null -w '%{http_code} %{time_total}' --max-time 10 -X POST "$(url "$s")/internal/reset")
	check "$s reset 204 within 5 s ($r)" test "${r% *}" = 204 -a "$(awk -v t="${r#* }" 'BEGIN{print (t <= 5)}')" = 1
done
check "all four ready within 60 s" wait_ready 60 "${SERVICES[@]}"
r=$(order)
check "baseline order 201" test "$(code_of "$r")" = 201

echo "== db_query per statement and catch-all"
rid=$(cat /proc/sys/kernel/random/uuid)
check "order with known request id 201" test "$(status -X POST "$GW/api/orders" -H "X-Request-ID: $rid" \
	-d '{"user_id":2,"items":[{"product_id":4,"qty":1},{"product_id":9,"qty":2}]}')" = 201
for s in orders:3 inventory:5 payments:4; do
	svc=${s%:*} want=${s#*:}
	got=$(docker logs "$svc" 2>&1 | jq -c --arg id "$rid" 'select(.event == "db_query" and .request_id == $id)' | wc -l)
	check "$svc wrote $want db_query lines for the order (got $got)" test "$got" -eq "$want"
	check "$svc pool_wait_ms is 0 after the first statement" sh -c "docker logs $svc 2>&1 | jq -s -e --arg id $rid '[.[] | select(.event == \"db_query\" and .request_id == \$id)] | .[2:] | all(.pool_wait_ms == 0)' >/dev/null"
done
r=$(curl -s -w '\n%{http_code}' "$GW/api/nope")
check "unknown route 404 not_found JSON" test "$(code_of "$r") $(err_of "$r")" = "404 not_found"
r=$(curl -s -w '\n%{http_code}' -X DELETE "$GW/api/orders")
check "wrong method 405 method_not_allowed JSON" test "$(code_of "$r") $(err_of "$r")" = "405 method_not_allowed"
check "catch-all is not logged" sh -c "! docker logs gateway 2>&1 | jq -e 'select(.event == \"http_request\" and (.status == 405 or (.route | test(\"nope\"))))' >/dev/null"
check "catch-all is not measured" sh -c "! curl -s $GW/metrics | grep -Eq 'nope|status=\"405\"'"

echo "== faults: start, effect, stop"
f="$RUN-latency"
check "high_latency start 201" test "$(fault inventory "$f" high_latency '{"latency_ms":300}')" = 201
check "duplicate type rejected 409" test "$(fault inventory "$RUN-dup" high_latency '{"latency_ms":300}')" = 409
check "duplicate fault_id rejected 409" test "$(fault inventory "$f" error_rate '{"rate":1}')" = 409
check "invalid params rejected 400" test "$(fault inventory "$RUN-bad" error_rate '{"rate":2}')" = 400
r=$(product)
check "high_latency slows product ($(time_of "$r") s)" ge "$(time_of "$r")" 0.3
check "high_latency stop 204" test "$(unfault inventory "$f")" = 204
check "unknown fault 404" test "$(unfault inventory "$f")" = 404

f="$RUN-errors"
check "error_rate start 201" test "$(fault inventory "$f" error_rate '{"rate":1}')" = 201
check "inventory error body is plain internal" test "$(curl -s "$(url inventory)/products/1" | jq -c '.error | {code, message}')" = '{"code":"internal","message":"internal error"}'
r=$(product)
check "error_rate gives 502 upstream_error at gateway" test "$(code_of "$r") $(err_of "$r")" = "502 upstream_error"
check "error_rate stop 204" test "$(unfault inventory "$f")" = 204

f="$RUN-dbslow"
check "db_slow start 201" test "$(fault inventory "$f" db_slow '{"latency_ms":300}')" = 201
r=$(product)
check "db_slow slows product ($(time_of "$r") s)" ge "$(time_of "$r")" 0.3
check "db_slow on gateway rejected 400" test "$(fault gateway "$RUN-gwdb" db_slow '{"latency_ms":300}')" = 400
check "db_slow stop 204" test "$(unfault inventory "$f")" = 204

f="$RUN-pool"
check "db_pool_exhaustion start 201" test "$(fault payments "$f" db_pool_exhaustion '{"held_conns":10}')" = 201
sleep 0.5
r=$(order)
check "pool exhaustion on payments gives 502 at gateway ($(code_of "$r"))" test "$(code_of "$r")" = 502
check "payments logged pool_timeout" sh -c "docker logs --since $SINCE payments 2>&1 | jq -e 'select(.event == \"db_query\" and .outcome == \"pool_timeout\")' >/dev/null"
check "db_pool_exhaustion stop 204" test "$(unfault payments "$f")" = 204
r=$(order)
check "order works after pool is released" test "$(code_of "$r")" = 201

f="$RUN-cpu"
cpu0=$(metric orders process_cpu_seconds_total)
check "cpu_hog start 201" test "$(fault orders "$f" cpu_hog '{"cores":1}')" = 201
sleep 2
cpu1=$(metric orders process_cpu_seconds_total)
check "cpu_hog burns CPU ($cpu0 -> $cpu1)" ge "$(awk -v a="$cpu0" -v b="$cpu1" 'BEGIN{print b - a}')" 1
check "cpu_hog stop 204" test "$(unfault orders "$f")" = 204

f="$RUN-leak"
check "memory_leak start 201" test "$(fault payments "$f" memory_leak '{"rate_mb_per_s":20,"max_mb":60}')" = 201
sleep 4
heap=$(metric payments go_memstats_heap_inuse_bytes)
check "memory_leak grows heap ($heap B)" ge "$heap" 40000000
check "memory_leak stop 204" test "$(unfault payments "$f")" = 204

f="$RUN-expire"
check "short error_rate on gateway start 201" test "$(fault gateway "$f" error_rate '{"rate":1}' 2)" = 201
check "gateway fails while active" test "$(status "$GW/api/products/1")" = 500
sleep 3
check "fault expired by itself" test "$(faults_count gateway)" = 0
check "gateway recovers after expiry" test "$(status "$GW/api/products/1")" = 200

check "DELETE /internal/faults 204" test "$(status -X DELETE "$(url orders)/internal/faults")" = 204

echo "== crash: docker kill / start inventory"
docker kill inventory >/dev/null
r=$(product)
check "product 503 upstream_unavailable" test "$(code_of "$r") $(err_of "$r")" = "503 upstream_unavailable"
r=$(order)
check "order 502 upstream_error at gateway (orders answered 5xx)" test "$(code_of "$r") $(err_of "$r")" = "502 upstream_error"
check "orders answered 503 upstream_unavailable" sh -c "docker logs --since $SINCE orders 2>&1 | jq -e 'select(.event == \"http_request\" and .status == 503 and .error_code == \"upstream_unavailable\")' >/dev/null"
for s in orders gateway; do
	check "$s logged conn_refused" sh -c "docker logs --since $SINCE $s 2>&1 | jq -e 'select(.event == \"upstream_call\" and .target == \"inventory\" and .outcome == \"conn_refused\")' >/dev/null"
done
docker start inventory >/dev/null
check "inventory ready again within 60 s" wait_ready 60 inventory
r=$(order)
check "order 201 after restart" test "$(code_of "$r")" = 201

echo "== cascade: high_latency 1500 ms on inventory"
f="$RUN-cascade"
check "high_latency start 201" test "$(fault inventory "$f" high_latency '{"latency_ms":1500}')" = 201
r=$(order)
check "order 502 upstream_error at gateway (orders answered 5xx)" test "$(code_of "$r") $(err_of "$r")" = "502 upstream_error"
check "orders answered 504 upstream_timeout" sh -c "docker logs --since $SINCE orders 2>&1 | jq -e 'select(.event == \"http_request\" and .status == 504 and .error_code == \"upstream_timeout\")' >/dev/null"
r=$(product)
check "product 504 upstream_timeout at gateway" test "$(code_of "$r") $(err_of "$r")" = "504 upstream_timeout"
check "orders logged timeout to inventory" sh -c "docker logs --since $SINCE orders 2>&1 | jq -e 'select(.event == \"upstream_call\" and .target == \"inventory\" and .outcome == \"timeout\")' >/dev/null"
check "high_latency stop 204" test "$(unfault inventory "$f")" = 204

echo "== logs and metrics"
for s in "${SERVICES[@]}"; do
	check "$s logs are JSON lines" sh -c "docker logs $s 2>&1 | jq -c . >/dev/null"
done
leak='smoke-|high_latency|error_rate|db_slow|db_pool_exhaustion|cpu_hog|memory_leak|/internal|fault'
for s in "${SERVICES[@]}"; do
	check "$s logs reveal no fault" sh -c "! docker logs $s 2>&1 | grep -Eq '$leak'"
	check "$s metrics reveal no fault" sh -c "! curl -s $(url "$s")/metrics | grep -Eq '$leak'"
done

echo "== final reset"
for s in "${SERVICES[@]}"; do
	check "$s reset 204" test "$(status -X POST "$(url "$s")/internal/reset")" = 204
done

echo
echo "passed $PASS, failed $FAIL"
[ "$FAIL" -eq 0 ]
