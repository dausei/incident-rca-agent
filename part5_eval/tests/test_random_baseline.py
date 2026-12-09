from rca_eval.contracts import FAULT_TYPES, SERVICES
from rca_eval.methods import RandomBaseline
from rca_eval.metrics import summarize
from rca_eval.runner import run_one, score
from synthetic import synthetic_incidents


def test_output_follows_contract():
    item = synthetic_incidents(1)[0]
    r = RandomBaseline(seed=0).diagnose(item.incident)
    r.validate()
    assert sorted(r.service_ranking) == sorted(SERVICES)
    assert r.evidence == [] and r.usage.cost_usd == 0 and r.next_check is None


def test_same_seed_same_answers_different_seed_differs():
    items = synthetic_incidents(50)
    a = [RandomBaseline(seed=1).diagnose(x.incident).to_dict() for x in items]
    b = [RandomBaseline(seed=1).diagnose(x.incident).to_dict() for x in reversed(items)]
    c = [RandomBaseline(seed=2).diagnose(x.incident).to_dict() for x in items]
    assert a == list(reversed(b))   # order does not matter
    assert a != c


def test_chance_levels_on_many_incidents():
    # 4 services -> top-1 ~ 25%; 7 fault types -> accuracy ~ 14.3%.
    items = synthetic_incidents(8000, seed=7)
    m = RandomBaseline(seed=0)
    s = summarize([score(m, it, *run_one(m, it)) for it in items])
    assert abs(s["top1"] - 1 / len(SERVICES)) < 0.02
    assert abs(s["fault_type_accuracy"] - 1 / len(FAULT_TYPES)) < 0.02


def test_runs_on_daulet_mock(mock_items):
    m = RandomBaseline(seed=0)
    for it in mock_items:
        resp, err = run_one(m, it)
        assert err is None and resp.incident_id == it.incident.id
