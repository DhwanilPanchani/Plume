import pathlib, sys, numpy as np, pandas as pd, pytest
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1])); sys.path.insert(0, str(pathlib.Path(__file__).parent))
from plume_model import config as C
from plume_model.features import build_frame
from plume_model.model import Model, exceed_prob
from plume_model.scoring import score
import synth

@pytest.fixture(scope="module")
def data():
    feat, obs = synth.make(n_sites=8, days=30, seed=0)
    return feat, obs, build_frame(feat, obs, True)

def test_feature_alignment_matches_spike_definitions(data):
    feat, obs, fr = data
    r = fr[(fr.site_id == 3) & (fr.lead == 6)].sort_values("run_ts").iloc[40]
    s = obs[obs.site_id == 3].set_index("ts").pm25; t0 = r.run_ts
    assert r.obs_l1 == pytest.approx(s[t0 - pd.Timedelta(hours=1)]) and r.obs_l24 == pytest.approx(s[t0 - pd.Timedelta(hours=24)])
    assert r.obs_mean24 == pytest.approx(s[t0 - pd.Timedelta(hours=24): t0 - pd.Timedelta(hours=1)].mean())
    assert r.obs_max24 == pytest.approx(s[t0 - pd.Timedelta(hours=24): t0 - pd.Timedelta(hours=1)].max())
    assert r.y == pytest.approx(s[t0 + pd.Timedelta(hours=6)])                      # target = obs stamped at valid time
    assert r.valid == t0 + pd.Timedelta(hours=6) and r.wspd == pytest.approx(np.hypot(r.u10, r.v10))

def test_no_leakage_from_observations_at_or_after_issue(data):
    feat, obs, fr = data
    t0 = pd.Timestamp("2023-08-10 12:00", tz="UTC")
    tampered = obs.copy(); tampered.loc[tampered.ts >= t0, "pm25"] = 9999.0       # corrupt everything the issue can't know
    fr2 = build_frame(feat[feat.run_ts == t0], tampered, False); fr1 = fr[fr.run_ts == t0]
    cols = C.LAG_FEATS
    a = fr1.sort_values(["site_id", "lead"])[cols].reset_index(drop=True); b = fr2.sort_values(["site_id", "lead"])[cols].reset_index(drop=True)
    pd.testing.assert_frame_equal(a, b, check_dtype=False)

def test_train_predict_save_load_roundtrip(data, tmp_path):
    _, _, fr = data
    m = Model().fit(fr); m.save(tmp_path / "m"); m2 = Model.load(tmp_path / "m")
    x = fr.dropna(subset=["y", "obs_last6", "h_sfc"]); x = x[x.lead == 6].head(50)
    q1, q2 = m.predict_raw(x, 6), m2.predict_raw(x, 6)
    np.testing.assert_allclose(q1, q2, rtol=1e-6)
    assert (np.diff(q1, axis=1) >= 0).all() and (q1 >= 0).all()                  # monotone, non-negative quantiles
    assert q1.shape[1] == len(C.QLEVELS)
    for k in ("persistence", "lag_only"): assert m2.predict_raw(x, 6, k).shape == q1.shape

def test_exceedance_probability_monotone_and_bounded(data):
    _, _, fr = data
    m = Model().fit(fr); x = fr.dropna(subset=["y", "obs_last6", "h_sfc"]); x = x[x.lead == 3].head(40)
    Q = m.predict_raw(x, 3); p35, p55 = exceed_prob(Q, 35.5), exceed_prob(Q, 55.5)
    assert ((p35 >= 0) & (p35 <= 1)).all() and (p55 <= p35 + 1e-12).all()      # P(>55.5) <= P(>35.5)

def test_cqr_widens_an_undercovering_model_toward_nominal():
    # small noisy training set => under-dispersed model; calibrate on a separate block; test on a third
    feat, obs = synth.make(n_sites=10, days=60, seed=1)
    fr = build_frame(feat, obs, True); fr = fr.dropna(subset=["y", "obs_last6", "h_sfc"])
    runs = np.sort(fr.run_ts.unique()); tr = fr[fr.run_ts < runs[len(runs) // 3]]; cal = fr[(fr.run_ts >= runs[len(runs) // 3 + 4]) & (fr.run_ts < runs[2 * len(runs) // 3])]
    te = fr[fr.run_ts >= runs[2 * len(runs) // 3 + 4]]
    m = Model().fit(tr, with_lag_only=False); m.fit_conformal(cal)
    i10, i90 = C.QLEVELS.index(0.1), C.QLEVELS.index(0.9)
    def cov(Q, x): return float(np.mean((x.y.values >= Q[:, i10]) & (x.y.values <= Q[:, i90])))
    for L in (3, 12):
        x = te[te.lead == L]; raw = m.predict_raw(x, L); cal_q = m.calibrate_q(raw, L)
        before, after = cov(raw, x), cov(cal_q, x)
        assert (np.diff(cal_q, axis=1) >= 0).all()
        assert abs(after - 0.8) <= abs(before - 0.8) + 0.02, (L, before, after)   # calibration must not move us away from 80%
        assert 0.70 <= after <= 0.90, (L, before, after)

def test_scoring_perfect_and_degenerate():
    n = 400; rng = np.random.default_rng(0); y = rng.gamma(2, 8, n)
    Q = np.tile(y[:, None], (1, len(C.QLEVELS)))                                   # perfect point forecast
    rows = pd.DataFrame({"site_id": rng.integers(1, 6, n), "issue": pd.Timestamp("2023-08-20", tz="UTC") + pd.to_timedelta(rng.integers(0, 6, n), unit="D"),
                         "lead": 3, "y": y, "obs_last6": y * 0.9})
    out = score(rows, {"lightgbm_cal": Q, "lightgbm_raw": Q, "persistence": Q * 1.5}, reps=50)
    r = out["per_lead"][3]
    assert r["lightgbm_cal"]["pinball"] == pytest.approx(0, abs=1e-9) and r["lightgbm_cal"]["cov80"] == 1.0
    assert r["persistence"]["pinball"] > 0 and r["lightgbm_cal"]["bss_35.5"] >= 0
    d = [x for x in out["diffs"] if x["a"] == "lightgbm_cal" and x["b"] == "persistence"][0]
    assert d["delta_pinball"] < 0 and d["excludes_zero"]
