import dataclasses

import pytest

from rca_eval.contracts import (SCHEMA_VERSION, SERVICES, ContractError, Evidence, Incident,
                                MethodResponse, Usage, ground_truth_from_store)

ROW = {"experiment_id": "EXP-001", "split": "single", "root_cause_service": "inventory",
       "fault_type": "high_latency", "affected_services": ["orders", "gateway"],
       "fault_start": "2026-12-07T10:00:20.000Z"}


def test_ground_truth_from_store():
    split, gt = ground_truth_from_store(ROW)
    assert split == "single"
    assert gt.root_cause_service == "inventory" and gt.affected_services == ("orders", "gateway")


@pytest.mark.parametrize("key,value", [("split", "train"),
                                       ("root_cause_service", "postgres"),
                                       ("fault_type", "latency")])
def test_bad_values_rejected(key, value):
    with pytest.raises(ContractError):
        ground_truth_from_store({**ROW, key: value})


def test_method_view_hides_answer():
    fields = {f.name for f in dataclasses.fields(Incident)}
    assert fields == {"id", "window", "telemetry"}


FULL = ["orders", "gateway", "payments", "inventory"]


def _resp(**kw):
    base = dict(incident_id="EXP-001", method="x", root_cause_service="orders",
                fault_type=None, service_ranking=FULL)
    return MethodResponse(**{**base, **kw})


def test_response_validate_and_roundtrip():
    r = _resp(evidence=[Evidence("metric", "orders", metric="db_pool_wait_seconds",
                                 window={"from": "2026-12-07T10:00:20Z", "to": "2026-12-07T10:00:40Z"})],
              usage=Usage(latency_s=1.5, tool_calls=7, model="m"), confidence=0.8,
              affected_services=["gateway"])
    r.validate()
    assert r.schema_version == SCHEMA_VERSION and r.status == "ok"
    assert MethodResponse.from_dict(r.to_dict()) == r


@pytest.mark.parametrize("kw", [
    {"root_cause_service": "db"},
    {"service_ranking": ["gateway", "orders", "payments", "inventory"]},   # [0] != root cause
    {"service_ranking": ["orders", "gateway"]},                            # not all 4
    {"service_ranking": []},
    {"status": "weird"},
    {"confidence": 1.5},
    {"affected_services": ["postgres"]},
    {"evidence": [Evidence("trace", "orders")]},
])
def test_response_rejected(kw):
    with pytest.raises(ContractError):
        _resp(**kw).validate()


def test_broken_answer_needs_no_root_cause():
    for st in ("parse_error", "timeout", "budget_exceeded"):
        _resp(status=st, root_cause_service=None, service_ranking=[]).validate()


def test_from_dict_agent_json():
    """What Fazil's agent sends: extra keys ignored, metric evidence without record_id."""
    d = {"schema_version": "1.0", "incident_id": "EXP-002", "status": "ok",
         "root_cause_service": "inventory", "service_ranking": ["inventory", "orders", "gateway", "payments"],
         "fault_type": "db_pool_exhaustion", "confidence": 0.7, "something_new": 1,
         "evidence": [{"source": "log", "record_id": "EXP-002:inventory:5", "service": "inventory",
                       "timestamp": "2026-12-07T10:00:21Z", "quote": "pool_timeout"},
                      {"source": "metric", "record_id": None, "service": "inventory",
                       "metric": "db_pool_in_use", "window": {"from": "a", "to": "b"}}],
         "usage": {"input_tokens": 10, "output_tokens": 5, "cost_usd": 0.01, "latency_s": 12.0,
                   "tool_calls": 6, "model": "m"}}
    r = MethodResponse.from_dict(d)
    r.validate()
    assert r.usage.tool_calls == 6 and r.evidence[1].window == {"from": "a", "to": "b"}
    assert sorted(r.service_ranking) == sorted(SERVICES)
