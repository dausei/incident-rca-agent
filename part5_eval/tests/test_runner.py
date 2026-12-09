import json

import pytest
import yaml

from rca_eval.contracts import SERVICES, MethodResponse, Usage
from rca_eval.methods import Method
from rca_eval.metrics import summarize
from rca_eval.runner import main, run_one, score
from synthetic import synthetic_incidents


def test_end_to_end_on_daulet_mock(tmp_path, mock_config):
    cfg = {**mock_config, "output_dir": str(tmp_path / "results")}
    p = tmp_path / "config.yaml"
    p.write_text(yaml.safe_dump(cfg))
    out = main(["--config", str(p)])
    rows = [json.loads(l) for l in (out / "responses.jsonl").read_text().splitlines()]
    assert len(rows) == 7 * len(cfg["methods"])
    m = json.loads((out / "metrics.json").read_text())
    assert m["data_mode"] == "mock" and out.name.startswith("mock_")
    assert set(m["metrics"]) == {x["name"] for x in cfg["methods"]}
    assert m["metrics"]["rules"]["all"]["n_errors"] == 0


class Perfect(Method):
    """Cheats via a lookup table, to test scoring only."""
    name = "perfect"

    def __init__(self, answers):
        self.answers = answers

    def diagnose(self, incident):
        svc, ft = self.answers[incident.id]
        return MethodResponse(incident_id=incident.id, method=self.name,
                              root_cause_service=svc, fault_type=ft,
                              service_ranking=[svc] + [s for s in SERVICES if s != svc])


class NoFaultType(Perfect):
    name = "baro_like"

    def diagnose(self, incident):
        r = super().diagnose(incident)
        r.fault_type = None
        return r


class Broken(Method):
    name = "broken"

    def diagnose(self, incident):
        raise RuntimeError("boom")


def test_scoring_perfect_none_and_broken():
    items = synthetic_incidents(10)
    answers = {x.incident.id: (x.ground_truth.root_cause_service, x.ground_truth.fault_type)
               for x in items}
    for method, top1, fa, n_ft in [(Perfect(answers), 1.0, 1.0, 10),
                                   (NoFaultType(answers), 1.0, None, 0),
                                   (Broken(), 0.0, 0.0, 10)]:
        s = summarize([score(method, it, *run_one(method, it)) for it in items])
        assert s["top1"] == top1
        assert s["fault_type_accuracy"] == fa
        assert s["n_fault_type"] == n_ft
    s = summarize([score(Broken(), it, *run_one(Broken(), it)) for it in items])
    assert s["n_errors"] == 10 and s["latency_ms"] is None


class TimesOut(Method):
    """Returns a broken answer itself, as the agent would on a timeout."""
    name = "times_out"

    def diagnose(self, incident):
        return MethodResponse(incident_id=incident.id, method=self.name, root_cause_service=None,
                              fault_type=None, status="timeout",
                              usage=Usage(input_tokens=100, cost_usd=0.5, latency_s=60.0, tool_calls=3))


def test_broken_status_is_a_miss_but_costs_count():
    items = synthetic_incidents(4)
    rows = [score(TimesOut(), it, *run_one(TimesOut(), it)) for it in items]
    assert all(r["status"] == "timeout" and r["error"] is None for r in rows)
    s = summarize(rows)
    assert s["top1"] == 0.0 and s["top3"] == 0.0 and s["fault_type_accuracy"] == 0.0
    assert s["n_failed"] == 4 and s["failed_by_status"] == {"timeout": 4}
    assert s["cost_usd"]["total"] == pytest.approx(2.0) and s["tool_calls_mean"] == 3
    assert rows[0]["usage"]["latency_s"] == 60.0  # the method's own time is kept


def test_crash_status_is_exception():
    it = synthetic_incidents(1)[0]
    row = score(Broken(), it, *run_one(Broken(), it))
    assert row["status"] == "exception" and "boom" in row["error"]


def test_latency_is_measured():
    it = synthetic_incidents(1)[0]
    m = Perfect({it.incident.id: ("orders", "crash")})
    resp, err = run_one(m, it)
    assert err is None and resp.latency_ms is not None and resp.latency_ms >= 0
    assert resp.usage.latency_s == pytest.approx(resp.latency_ms / 1000)  # filled in by the runner


def test_blamed_victim_flag():
    it = next(x for x in synthetic_incidents(200) if x.ground_truth.affected_services)
    victim = it.ground_truth.affected_services[0]
    m = Perfect({it.incident.id: (victim, "crash")})
    row = score(m, it, *run_one(m, it))
    assert row["blamed_victim"] and not row["top1_correct"]


def test_unknown_method_rejected(tmp_path, mock_config):
    cfg = {**mock_config, "methods": [{"name": "b9"}]}
    p = tmp_path / "config.yaml"
    p.write_text(yaml.safe_dump(cfg))
    with pytest.raises(ValueError):
        main(["--config", str(p)])
