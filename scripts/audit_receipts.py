import json


class IncompleteScan(ValueError):
    def __init__(self, report):
        super().__init__(f"SAST status={report.get('status')}, parse_errors={report.get('parse_errors', 0)}")
        self.report = report


def parse_sast_receipt(output):
    report = json.loads(output)
    if not isinstance(report, dict):
        raise ValueError("SAST receipt must be a JSON object")
    scanned = report.get("scanned_files")
    if type(scanned) is not int or scanned < 0 or not isinstance(report.get("findings"), list):
        raise ValueError("SAST receipt requires a scanned file count and a findings list")
    if report.get("status") not in ("OK", "COMPLETED") or report.get("budget_exhausted") or report.get("parse_errors"):
        raise IncompleteScan(report)
    return report


def ui_capture_metrics(captures):
    if not {"desktop", "mobile"}.issubset(capture["name"] for capture in captures):
        raise ValueError("missing desktop or mobile capture")
    violations = 0
    overflow = 0
    for capture in captures:
        inspection = capture.get("inspection") or {}
        overflow_px = inspection.get("horizontal_overflow_px")
        axe = inspection.get("axe") or {}
        rules = axe.get("violations")
        if capture.get("status") != "PASS" or type(overflow_px) is not int or overflow_px < 0:
            raise ValueError(f"{capture['name']}: missing layout measurement")
        if axe.get("status") not in ("PASS", "FAIL") or not isinstance(rules, list):
            raise ValueError(f"{capture['name']}: missing axe results")
        if axe["status"] == "FAIL" and not rules:
            raise ValueError(f"{capture['name']}: axe failed without a violation list entry")
        violations += len(rules)
        overflow = max(overflow, overflow_px)
    return violations, overflow
