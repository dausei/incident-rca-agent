import json
import os

import pytest

from rca_eval.contracts import SERVICES
from rca_eval.metrics import summarize
from rca_eval.methods.llm_baseline import Completion, LLMBaseline, build_prompt
from rca_eval.runner import build_methods, run_one, score

PRICE = {"input": 4.0, "output": 20.0}


class FixedClient:
    def __init__(self, answer, tokens=(1000, 100)):
        self.answer, self.tokens = answer, tokens

    def complete(self, system, user, schema):
        return Completion(json.dumps(self.answer), *self.tokens)


def test_mock_run_cost_and_evidence(mock_items, mock_stores):
    m = LLMBaseline(provider="mock", price_per_mtok=PRICE)
    rows = [score(m, it, *run_one(m, it), store=mock_stores[0]) for it in mock_items]
    assert all(r["error"] is None for r in rows), [r["error"] for r in rows]
    s = summarize(rows)
    # mock client reports 1500 input + 300 output tokens per call
    assert s["cost_usd"]["mean_per_incident"] == pytest.approx((1500 * 4 + 300 * 20) / 1e6)
    assert s["tokens"] == {"input_total": 1500 * len(rows), "output_total": 300 * len(rows)}
    assert s["n_evidence_cited"] > 0 and s["evidence_precision"] is not None


def test_prompt_has_no_answers(mock_items):
    for it in mock_items:
        p = build_prompt(it.incident)
        gt = it.ground_truth
        assert it.incident.id in p
        assert gt.fault_start not in p and gt.fault_end not in p
        assert "ground_truth" not in p and "cascade" not in p and "single" not in p
        for svc in SERVICES:
            assert f"- {svc}:" in p  # features for every service


def test_ranking_is_completed_and_root_first(mock_items):
    it = mock_items[0]
    m = LLMBaseline(client=FixedClient({"root_cause_service": "payments",
                                        "service_ranking": ["orders", "payments"],
                                        "fault_type": "crash", "evidence": [], "next_check": "x"}),
                    price_per_mtok=PRICE)
    r = m.diagnose(it.incident)
    r.validate()
    assert r.service_ranking[:2] == ["payments", "orders"] and sorted(r.service_ranking) == sorted(SERVICES)
    assert r.usage.cost_usd == pytest.approx((1000 * 4 + 100 * 20) / 1e6)
    assert r.next_check == "x"


def test_bad_answer_is_parse_error(mock_items):
    m = LLMBaseline(client=FixedClient({"root_cause_service": "postgres", "service_ranking": [],
                                        "fault_type": "crash", "evidence": [], "next_check": ""}),
                    price_per_mtok=PRICE)
    resp, err = run_one(m, mock_items[0])
    assert err is None and resp.status == "parse_error" and "postgres" in resp.details["error"]
    assert resp.usage.cost_usd > 0  # the failed call still cost money


def test_cut_off_answer_is_budget_exceeded(mock_items):
    from rca_eval.methods.llm_baseline import LLMFailure

    class CutOff:
        def complete(self, *a):
            raise LLMFailure("budget_exceeded", "max_tokens", 1000, 8000)

    resp, err = run_one(LLMBaseline(client=CutOff(), price_per_mtok=PRICE), mock_items[0])
    assert err is None and resp.status == "budget_exceeded" and resp.usage.output_tokens == 8000


def test_unknown_provider():
    with pytest.raises(ValueError):
        LLMBaseline(provider="nope")


def test_disabled_method_is_skipped():
    cfg = {"methods": [{"name": "random"}, {"name": "llm", "enabled": False}]}
    assert [m.name for m in build_methods(cfg)] == ["random"]


@pytest.mark.skipif(os.environ.get("RCA_LLM_LIVE") != "1",
                    reason="live call costs money; set RCA_LLM_LIVE=1 and ANTHROPIC_API_KEY")
def test_live_anthropic_call(mock_items):
    pytest.importorskip("anthropic")
    m = LLMBaseline(provider="anthropic", model=os.environ.get("RCA_LLM_MODEL", "claude-opus-5-5"),
                    effort="low", price_per_mtok=PRICE)
    resp, err = run_one(m, mock_items[0])
    assert err is None, err
    assert resp.usage.input_tokens > 0 and resp.usage.cost_usd > 0
