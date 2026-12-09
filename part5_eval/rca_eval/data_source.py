"""The one place that decides where incidents come from.

Both modes read Daulet's layout through `rca_telemetry` (methods DB
data/telemetry.duckdb + answers in data/private/); they differ only in
`data_dir`. Switch with `data.mode` in config.yaml (or --mode).

Methods get a `Telemetry` object (logs + metrics, read-only, no answers).
`GroundTruthStore` stays here and in the runner.
"""
from __future__ import annotations

import importlib
import sys
from pathlib import Path
from typing import Any

from .contracts import Incident, LabeledIncident, ground_truth_from_store


def find_telemetry_dir(setting: str | None, base_dir: str | Path = ".") -> Path:
    """Folder with Daulet's `rca_telemetry` package and `data/`.

    `auto` (or empty) looks for `telemetry/` next to the config file, then one
    level up, so it works whether part 5 sits at the repo root or in a subfolder.
    """
    base = Path(base_dir).resolve()
    if setting and setting != "auto":
        candidates = [base / setting]
    else:
        candidates = [base / "telemetry", base.parent / "telemetry"]
    for c in candidates:
        if (c / "rca_telemetry").is_dir():
            return c
    raise FileNotFoundError("rca_telemetry not found in: " + ", ".join(map(str, candidates)))


def import_rca_telemetry(telemetry_dir: Path):
    """Import Daulet's package, adding its folder to sys.path if needed."""
    try:
        return importlib.import_module("rca_telemetry")
    except ImportError:
        sys.path.insert(0, str(telemetry_dir))
        return importlib.import_module("rca_telemetry")


def open_stores(config: dict[str, Any], base_dir: str | Path = "."):
    """(GroundTruthStore for the runner, Telemetry for methods)."""
    data_cfg = config["data"]
    mode = data_cfg["mode"]
    if mode not in ("mock", "real"):
        raise ValueError(f"data.mode must be 'mock' or 'real', got {mode!r}")
    tdir = find_telemetry_dir(data_cfg.get("telemetry_dir"), base_dir)
    rt = import_rca_telemetry(tdir)
    data_dir = tdir / data_cfg[mode]["data_dir"]
    if not (data_dir / "telemetry.duckdb").is_file():
        raise FileNotFoundError(
            f"no {data_dir}/telemetry.duckdb (data.mode={mode}); "
            f"build it with: python -m rca_telemetry.convert --data {data_dir}")
    return rt.GroundTruthStore(str(data_dir)), rt.Telemetry(str(data_dir))


def load_incidents(config: dict[str, Any], base_dir: str | Path = ".",
                   stores=None) -> list[LabeledIncident]:
    store, telemetry = stores or open_stores(config, base_dir)
    splits = config["data"].get("splits")
    items = []
    for exp_id in store.list_experiments():
        split, gt = ground_truth_from_store(store.get_ground_truth(exp_id))
        if splits and split not in splits:
            continue
        incident = Incident(id=exp_id, window=telemetry.get_window(exp_id), telemetry=telemetry)
        items.append(LabeledIncident(incident=incident, split=split, ground_truth=gt))
    return items
