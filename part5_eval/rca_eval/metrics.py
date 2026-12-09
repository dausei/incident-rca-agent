"""Metrics: top-1 / top-3 root cause, fault-type accuracy, evidence precision /
recall, latency and cost of a diagnosis. Next-step usefulness comes later."""
from __future__ import annotations

from collections import Counter, defaultdict
from statistics import mean, median
from typing import Any, Iterable


def _percentile(values: list[float], q: float) -> float:
    s = sorted(values)
    k = (len(s) - 1) * q
    lo, hi = int(k), min(int(k) + 1, len(s) - 1)
    return s[lo] + (s[hi] - s[lo]) * (k - lo)


def summarize(rows: list[dict[str, Any]]) -> dict[str, Any]:
    """rows: per-incident results produced by the runner (see runner.score)."""
    n = len(rows)
    ft_rows = [r for r in rows if r["fault_type_correct"] is not None]
    lat = [r["latency_ms"] for r in rows if r["latency_ms"] is not None]
    ev = [r["evidence"] for r in rows if r.get("evidence")]
    n_cited = sum(e["n_cited"] for e in ev)
    ev_rec = [e for e in ev if e.get("recall") is not None]
    n_ref = sum(e["n_reference"] for e in ev_rec)
    # A method that never cites anything has no evidence recall (None, not 0).
    cites = n_cited > 0
    usage = [r["usage"] for r in rows if r.get("usage")]
    cost = [u["cost_usd"] for u in usage]
    return {
        "n": n,
        "n_errors": sum(1 for r in rows if r["error"]),
        # Broken answers by status (parse_error, timeout, budget_exceeded,
        # exception = crashed). All of them count as misses above.
        "n_failed": sum(1 for r in rows if r.get("status", "ok") != "ok"),
        "failed_by_status": dict(sorted(Counter(r["status"] for r in rows
                                                if r.get("status", "ok") != "ok").items())),
        "top1": sum(r["top1_correct"] for r in rows) / n if n else None,
        # Root cause among the first 3 services of the ranking.
        "top3": sum(r.get("top3_correct", False) for r in rows) / n if n else None,
        # Methods that do not predict a fault type (B3) are left out here.
        "fault_type_accuracy": (sum(r["fault_type_correct"] for r in ft_rows) / len(ft_rows)
                                if ft_rows else None),
        "n_fault_type": len(ft_rows),
        # Micro-average over all cited items. None = the method cites nothing
        # (B0, B1, B3) or nobody labeled reference evidence (recall).
        "evidence_precision": sum(e["n_valid"] for e in ev) / n_cited if n_cited else None,
        # Share of labeled incidents where a valid citation hit the reference set.
        "evidence_recall": (sum(e["hit"] for e in ev_rec) / len(ev_rec)
                            if ev_rec and cites else None),
        # Classic: reference records hit / all reference records.
        "evidence_recall_records": (sum(e["n_reference_hit"] for e in ev_rec) / n_ref
                                    if n_ref and cites else None),
        "n_evidence_cited": n_cited,
        # Cost of a diagnosis. Baselines without an LLM cost 0.
        "cost_usd": {"total": sum(cost), "mean_per_incident": mean(cost) if cost else 0.0},
        "tokens": {"input_total": sum(u["input_tokens"] for u in usage),
                   "output_total": sum(u["output_tokens"] for u in usage)},
        "tool_calls_mean": (mean(u.get("tool_calls") or 0 for u in usage) if usage else 0.0),
        "latency_ms": ({"mean": mean(lat), "p50": median(lat),
                        "p95": _percentile(lat, 0.95), "max": max(lat)} if lat else None),
    }


def summarize_by(rows: Iterable[dict[str, Any]]) -> dict[str, dict[str, Any]]:
    """{method: {split | 'all': summary}}. Splits are reported separately so
    cascade (the key number) is never mixed with tuning."""
    grouped: dict[str, dict[str, list]] = defaultdict(lambda: defaultdict(list))
    for r in rows:
        grouped[r["method"]][r["split"]].append(r)
        grouped[r["method"]]["all"].append(r)
    return {m: {s: summarize(v) for s, v in sorted(by.items())}
            for m, by in grouped.items()}


def summarize_by_fault_type(rows: Iterable[dict[str, Any]]) -> dict[str, dict[str, Any]]:
    """{method: {true fault type: summary}}: which kinds of faults each method gets right."""
    grouped: dict[str, dict[str, list]] = defaultdict(lambda: defaultdict(list))
    for r in rows:
        grouped[r["method"]][r["gt_fault_type"]].append(r)
    return {m: {ft: summarize(v) for ft, v in sorted(by.items())} for m, by in grouped.items()}
