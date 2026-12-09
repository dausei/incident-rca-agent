import os
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(Path(__file__).resolve().parent))

# Daulet's telemetry folder (rca_telemetry + mock data): ./telemetry or
# ../telemetry next to this project. Override with RCA_TELEMETRY_DIR.
# Without it (or without data/telemetry.duckdb) the tests that need data are skipped.
_CANDIDATES = ([Path(os.environ["RCA_TELEMETRY_DIR"])] if os.environ.get("RCA_TELEMETRY_DIR")
               else [ROOT / "telemetry", ROOT.parent / "telemetry"])
TELEMETRY_DIR = next((c for c in _CANDIDATES if (c / "rca_telemetry").is_dir()), _CANDIDATES[0])


@pytest.fixture(scope="session")
def telemetry_dir():
    if not (TELEMETRY_DIR / "rca_telemetry").is_dir():
        pytest.skip(f"Daulet's telemetry not found at {TELEMETRY_DIR}")
    if not (TELEMETRY_DIR / "data" / "telemetry.duckdb").is_file():
        pytest.skip(f"no {TELEMETRY_DIR}/data/telemetry.duckdb; run: python -m rca_telemetry.convert --data data")
    pytest.importorskip("duckdb")
    return TELEMETRY_DIR


@pytest.fixture(scope="session")
def mock_config(telemetry_dir):
    return {
        "data": {"mode": "mock", "splits": None, "telemetry_dir": str(telemetry_dir),
                 "mock": {"data_dir": "data"},
                 "real": {"data_dir": "no_real_data_yet"}},
        "methods": [{"name": "random", "params": {"seed": 0}},
                    {"name": "rules", "params": {"rules_path": str(ROOT / "rules" / "b1_rules.yaml")}}],
        "output_dir": "results",
    }


@pytest.fixture(scope="session")
def mock_stores(mock_config):
    from rca_eval.data_source import open_stores
    return open_stores(mock_config)


@pytest.fixture(scope="session")
def mock_items(mock_config, mock_stores):
    from rca_eval.data_source import load_incidents
    return load_incidents(mock_config, stores=mock_stores)
