"""Score independent annotations against previously generated result.json files."""

import argparse
import json
from pathlib import Path

import numpy as np
from scipy.optimize import linear_sum_assignment

FIELDS = ("start_s", "turn_s", "end_s")


def score(cases: list[tuple[list[dict], dict | None]]) -> dict:
    exact = missing = matched = expected_count = observed_count = 0
    coverages, errors = [], []
    for expected, result in cases:
        for rep in expected:
            if not 0 <= rep["start_s"] < rep["turn_s"] < rep["end_s"]:
                raise ValueError("invalid_reference_boundaries")
        expected_count += len(expected)
        if result is None:
            missing += 1
            coverages.append(0.0)
            continue
        observed = result["repetitions"]
        manual = result.get("definitions", {}).get("phase_duration", {}).get("provenance") == "manual"
        if manual or any(rep.get("provenance") == "manual" for rep in observed):
            raise ValueError("manual_results_cannot_validate_detector")
        coverage = result["summary"]["coverage"]
        if not 0 <= coverage <= 1:
            raise ValueError("invalid_observation_coverage")
        coverages.append(coverage)
        if coverage == 0:
            missing += 1
            continue
        observed_count += len(observed)
        exact += len(expected) == len(observed)
        if not expected or not observed:
            continue
        # Match once, by overlap, without treating unmatched cycles as successful
        # boundary estimates. Recall and precision are reported with timing error.
        overlaps = np.zeros((len(expected), len(observed)))
        for i, gold in enumerate(expected):
            for j, candidate in enumerate(observed):
                intersection = min(gold["end_s"], candidate["end_s"]) - max(
                    gold["start_s"], candidate["start_s"]
                )
                union = max(gold["end_s"], candidate["end_s"]) - min(
                    gold["start_s"], candidate["start_s"]
                )
                overlaps[i, j] = max(0.0, intersection) / union
        rows, cols = linear_sum_assignment(overlaps, maximize=True)
        for i, j in zip(rows, cols):
            if overlaps[i, j] >= 0.5:
                matched += 1
                errors.extend(1000 * abs(expected[i][k] - observed[j][k]) for k in FIELDS)
    return {
        "clips": len(cases),
        "exact_count_fraction": exact / len(cases) if cases else None,
        "no_observations_fraction": missing / len(cases) if cases else None,
        "mean_frame_coverage": float(np.mean(coverages)) if coverages else None,
        "complete_cycle_recall": matched / expected_count if expected_count else None,
        "complete_cycle_precision": matched / observed_count if observed_count else None,
        "matched_cycles": matched,
        "boundary_mae_median_ms": round(float(np.median(errors)), 2) if errors else None,
        "boundary_abs_error_p95_ms": round(float(np.percentile(errors, 95)), 2) if errors else None,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("manifest", type=Path)
    args = parser.parse_args()
    clips = json.loads(args.manifest.read_text())
    rows, stationary = [], []
    seen = set()
    for entry in clips:
        if entry["clip_id"] in seen:
            parser.error("duplicate clip_id")
        seen.add(entry["clip_id"])
        if entry["split"] != "holdout":
            continue
        result = entry.get("result")
        case = (
            entry["repetitions"],
            json.loads((args.manifest.parent / result).read_text()) if result else None,
        )
        rows.append(case)
        if entry["stationary_eligible"]:
            stationary.append(case)
    if not rows:
        parser.error("no holdout clips")
    print(json.dumps({"holdout": score(rows), "stationary_eligible": score(stationary)}, indent=2))


if __name__ == "__main__":
    main()
