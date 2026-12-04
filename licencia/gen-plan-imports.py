"""Regenerate per-plan Licencia entitlement-import files from conman-plans.json.

Which file goes in which Licencia dialog
----------------------------------------
Licencia has three separate import surfaces and they take three different
documents. Feeding the wrong one to the wrong dialog is the usual cause of
"JSON must be an array of entitlements or an object with an `entitlements`
array".

* Plan > Import Plan Entitlements  -> conman-plan-<slug>-entitlements.json
  (this script's output). One file per plan, opened on that plan's page.
  Accepts a bare array or {"entitlements": [...]} where each row is
  {featureKey, booleanValue|limitValue|meteredFree, softLimit}. featureKey is
  resolved to featureId server-side, so these files carry no UUIDs and are
  portable across tenants. Verified against production:
  POST /api/v1/plans/<planId>/entitlements/import -> 201
  {"created":0,"updated":N,...}. Import upserts; it never deletes a row that is
  absent from the file, so removing a feature means deleting it in the UI.
  Note the dialog needs a session JWT, but the same endpoint also accepts the
  `x-api-key: lic_live_...` header (it rejects `Authorization: Bearer`).
* Product > Import Features        -> conman-features.json (product-wide
  feature catalogue, not plan-specific). Same envelope idea: a bare array or
  {"features": [...]}. Also verified against production:
  POST /api/v1/products/<productId>/features/import -> 201
  {"created":0,"updated":15,...} for the 15 ConMan codes.
* Neither                          -> conman-plans.json. That is the multi-plan
  source of truth for apply-licencia-catalogue.ps1, which is also the only way
  to create the plans themselves and to *remove* entitlements (it rewrites the
  full set). Importing it into the entitlement dialog always fails.

    python licencia/gen-plan-imports.py
"""

import json
import pathlib

here = pathlib.Path(__file__).resolve().parent
doc = json.loads((here / "conman-plans.json").read_text(encoding="utf-8"))

for plan in doc["plans"]:
    ents = plan["entitlements"]
    rows = []
    for key, enabled in ents.get("features", {}).items():
        rows.append({"featureKey": key, "booleanValue": bool(enabled)})
    for key, value in ents.get("limits", {}).items():
        rows.append({"featureKey": key, "limitValue": int(value)})
    soft = set(ents.get("softLimits") or [])
    for key, value in ents.get("metered", {}).items():
        rows.append(
            {"featureKey": key, "meteredFree": int(value), "softLimit": key in soft}
        )

    out = here / f"conman-plan-{plan['slug']}-entitlements.json"
    out.write_text(json.dumps({"entitlements": rows}, indent=2) + "\n", encoding="utf-8")
    print(f"{out.name}: {len(rows)} rows")
