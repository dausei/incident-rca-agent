import csv

import pytest

from rca_eval.contracts import SERVICES, MethodResponse, Usage
from rca_eval.methods import Method, RandomBaseline
from rca_eval.metrics import summarize, summarize_by_fault_type
from rca_eval.runner import run_one, score, write_results
from rca_eval.metrics import summarize_by
from synthetic import synthetic_incidents


class FakeLLM(Method):
    """Always ranks the true culprit second and reports token usage (scoring test only)."""
    name = "llm"

    def __init__(self, truth):
        self.truth = truth

    def diagnose(self, incident):
        svc = self.truth[incident.id]
        other = next(s for s in SERVICES if s != svc)
        return MethodResponse(incident_id=incident.id, method=self.name, root_cause_service=other,
                              service_ranking=[other, svc] + [s for s in SERVICES if s not in (svc, other)],
                              fault_type="crash",
                              usage=Usage(input_tokens=1000, output_tokens=200, cost_usd=0.01))


@pytest.fixture
def rows():
    items = synthetic_incidents(40, seed=3)
    truth = {x.incident.id: x.ground_truth.root_cause_service for x in items}
    methods = [RandomBaseline(seed=0), FakeLLM(truth)]
    return [score(m, it, *run_one(m, it)) for m in methods for it in items]


def test_top3_cost_and_tokens(rows):
    s = summarize([r for r in rows if r["method"] == "llm"])
    assert s["top1"] == 0.0 and s["top3"] == 1.0
    assert s["cost_usd"]["total"] == pytest.approx(0.4)
    assert s["cost_usd"]["mean_per_incident"] == pytest.approx(0.01)
    assert s["tokens"] == {"input_total": 40000, "output_total": 8000}
    r = summarize([r for r in rows if r["method"] == "random"])
    assert r["cost_usd"]["total"] == 0 and r["top3"] >= r["top1"]


def test_by_fault_type(rows):
    by = summarize_by_fault_type(rows)
    assert sum(v["n"] for v in by["llm"].values()) == 40
    assert by["llm"]["crash"]["fault_type_accuracy"] == 1.0


def test_report_files(tmp_path, rows):
    pytest.importorskip("matplotlib")
    from rca_eval.report import make_report
    cfg = {"data": {"mode": "mock"}}
    run = write_results(rows, summarize_by(rows), cfg, tmp_path)
    out = make_report(run)
    for f in ("table_overall.csv", "table_by_fault_type.csv", "top1_top3.png",
              "accuracy_by_fault_type.png", "evidence.png", "cost_latency.png"):
        assert (out / f).stat().st_size > 0, f
    table = list(csv.DictReader(open(out / "table_overall.csv", encoding="utf-8")))
    llm_all = next(r for r in table if r["method"] == "llm" and r["split"] == "all")
    assert float(llm_all["top3"]) == 1.0 and float(llm_all["cost_usd_total"]) == pytest.approx(0.4)
    assert table[0]["method"] == "llm"  # fixed method order: agent, llm, rules, baro, random
