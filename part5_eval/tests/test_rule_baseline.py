from pathlib import Path

import pytest
import yaml

from rca_eval.contracts import Incident, SERVICES
from rca_eval.methods import RuleBaseline
from rca_eval.runner import run_one, score

RULES = Path(__file__).resolve().parents[1] / "rules" / "b1_rules.yaml"


def test_finds_each_mock_fault(mock_items):
    # Thresholds were checked on these 7 mock experiments: this tests the code, not B1 quality.
    m = RuleBaseline(RULES)
    for it in mock_items:
        row = score(m, it, *run_one(m, it))
        assert row["error"] is None, row["error"]
        assert row["top1_correct"] and row["fault_type_correct"], (it.incident.id, row["response"]["details"]["fired"])


def test_strongest_strategy_blames_victims(mock_items):
    m = RuleBaseline(RULES, culprit="strongest")
    rows = [score(m, it, *run_one(m, it)) for it in mock_items]
    assert any(r["blamed_victim"] for r in rows)


def test_response_details(mock_items):
    it = next(x for x in mock_items if x.ground_truth.fault_type == "crash")
    resp = RuleBaseline(RULES).diagnose(it.incident)
    resp.validate()
    assert sorted(resp.service_ranking) == sorted(SERVICES)
    assert set(resp.details["features"]) == set(SERVICES)
    fired = {(f["service"], f["rule"]) for f in resp.details["fired"]}
    assert (it.ground_truth.root_cause_service, "service_down") in fired  # up=0 rule


def test_thresholds_come_from_file(tmp_path, mock_items):
    doc = yaml.safe_load(RULES.read_text())
    for r in doc["rules"]:
        r["threshold"] *= 1e6
    p = tmp_path / "r.yaml"
    p.write_text(yaml.safe_dump(doc))
    resp = RuleBaseline(p).diagnose(mock_items[0].incident)
    assert resp.details["fallback"] and resp.details["fired"] == []


def test_no_telemetry_is_an_error():
    resp, err = run_one(RuleBaseline(RULES), _labeled(Incident(id="X")))
    assert resp is None and "no telemetry" in err


@pytest.mark.parametrize("bad", [{"fault_type": "latency"}, {"feature": "cpu"}, {"threshold": 0}])
def test_bad_rule_rejected(tmp_path, bad):
    rule = {"name": "x", "fault_type": "crash", "feature": "scrape_gap_s", "threshold": 5, **bad}
    p = tmp_path / "r.yaml"
    p.write_text(yaml.safe_dump({"rules": [rule]}))
    with pytest.raises(ValueError):
        RuleBaseline(p)


def _labeled(incident):
    from rca_eval.contracts import GroundTruth, LabeledIncident
    return LabeledIncident(incident, "single", GroundTruth("orders", "crash"))
