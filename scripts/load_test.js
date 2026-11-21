/**
 * k6 load test for ssp-scan-go /ocr — mirrors PT report JMeter profile.
 *
 * Run from ssp-scan-go/:
 *   k6 run scripts/load_test.js
 *   k6 run -e SCENARIO=baseline scripts/load_test.js
 *   k6 run -e SCENARIO=burst -e VUS=50 scripts/load_test.js
 *   k6 run -e SCENARIO=all scripts/load_test.js
 *   k6 run -e SCENARIO=staircase scripts/load_test.js
 *   k6 run -e SCENARIO=staircase -e MAX_RATE=8 -e STEP_RATE=2 -e STEP_DURATION=15s scripts/load_test.js
 *
 * Env:
 *   BASE_URL       default http://localhost:8180
 *   IMAGE          default testdata/sim_layout_a.jpeg
 *   TYPE           default SIM
 *   SCENARIO       baseline | low | moderate | high | peak | burst | staircase | all
 *   VUS            burst concurrency (default 10)
 *   MAX_RATE       staircase peak RPS (default 8)
 *   STEP_RATE      staircase RPS increment per step (default 2)
 *   STEP_DURATION  staircase hold duration per step (default 15s)
 */

import { check } from "k6";
import encoding from "k6/encoding";
import http from "k6/http";
import { Counter, Rate, Trend } from "k6/metrics";

const baseUrl = __ENV.BASE_URL || "http://localhost:8180";
// open() resolves relative to this script file, not the shell cwd.
const imagePath = __ENV.IMAGE || "../testdata/sim_layout_a.jpeg";
const scanType = __ENV.TYPE || "SIM";
const scenario = (__ENV.SCENARIO || "baseline").toLowerCase();

const ocrDuration = new Trend("ocr_duration", true);
const queueTime = new Trend("queue_time", true);
const serverTime = new Trend("server_time", true);
const contentOkRate = new Rate("content_ok_rate");
const slaPassRate = new Rate("sla_pass_rate");
const slaBreaches = new Counter("sla_breaches");

// Error-breakdown counters (surfaced in the summary).
const reqTotal = new Counter("req_total");
const reqOk = new Counter("req_ok");
const reqBadStatus = new Counter("req_bad_status");
const reqTransportErr = new Counter("req_transport_err");

// Pass gates — overridable via env so you can set realistic targets:
//   SLA_MS        per-request latency budget (default 3000)
//   MAX_FAIL_RATE max tolerated error fraction (default 0.05)
//   MIN_TPS       minimum throughput gate; 0 disables the TPS gate (default 0)
const SLA_MS = Number(__ENV.SLA_MS || 3000);
const MAX_FAIL_RATE = Number(__ENV.MAX_FAIL_RATE || 0.05);
const MIN_TPS = Number(__ENV.MIN_TPS || 0);

const imageB64 = encoding.b64encode(open(imagePath, "b"));
const payload = JSON.stringify({ image: imageB64, type: scanType });

// PT report: (name, arrivals, window_sec) using constant-arrival-rate
const PT_RAMPED = {
  baseline: {
    rate: 1,
    timeUnit: "1s",
    duration: "1s",
    preAllocatedVUs: 1,
    maxVUs: 2,
  },
  low: {
    rate: 1,
    timeUnit: "5s",
    duration: "50s",
    preAllocatedVUs: 5,
    maxVUs: 15,
  },
  moderate: {
    rate: 1,
    timeUnit: "3.6s",
    duration: "180s",
    preAllocatedVUs: 10,
    maxVUs: 60,
  },
  high: {
    rate: 1,
    timeUnit: "6s",
    duration: "600s",
    preAllocatedVUs: 20,
    maxVUs: 120,
  },
  peak: {
    rate: 4,
    timeUnit: "6s",
    duration: "1200s",
    preAllocatedVUs: 100,
    maxVUs: 250,
  },
};

function rampedScenario(key, cfg) {
  return {
    [`pt_${key}`]: {
      executor: "constant-arrival-rate",
      rate: cfg.rate,
      timeUnit: cfg.timeUnit,
      duration: cfg.duration,
      preAllocatedVUs: cfg.preAllocatedVUs,
      maxVUs: cfg.maxVUs,
    },
  };
}

function buildOptions() {
  const thresholds = {
    http_req_failed: [`rate<${MAX_FAIL_RATE}`],
    ocr_duration: [`avg<${SLA_MS}`],
  };
  if (MIN_TPS > 0) {
    thresholds.http_reqs = [`rate>${MIN_TPS}`];
  }

  if (scenario === "soak") {
    const rate = Number(__ENV.RATE || 6);
    const dur = __ENV.DURATION || "1m";
    return {
      scenarios: {
        ramp: {
          executor: "ramping-arrival-rate",
          startRate: 1,
          timeUnit: "1s",
          preAllocatedVUs: 10,
          maxVUs: 12000,
          stages: [
            { target: rate, duration: "7s" },
            { target: rate, duration: dur },
          ],
        },
      },
      thresholds,
    };
  }

  if (scenario === "staircase") {
    const maxRate = Number(__ENV.MAX_RATE || 8);   // peak RPS
    const stepRate = Number(__ENV.STEP_RATE || 2);  // RPS increment per step
    const stepDur = __ENV.STEP_DURATION || "15s";
    const stages = [];
    for (let r = stepRate; r <= maxRate; r += stepRate) {
      stages.push({ target: r, duration: "3s" });   // ramp to next step
      stages.push({ target: r, duration: stepDur }); // hold at step
    }
    stages.push({ target: 0, duration: "5s" }); // ramp down
    return {
      scenarios: {
        staircase: {
          executor: "ramping-arrival-rate",
          startRate: 0,
          timeUnit: "1s",
          preAllocatedVUs: 20,
          maxVUs: 60,
          stages,
        },
      },
      thresholds,
    };
  }

  if (scenario === "burst") {
    const vus = Number(__ENV.VUS || 10);
    return {
      scenarios: {
        burst: {
          executor: "per-vu-iterations",
          vus,
          iterations: 8,
          maxDuration: "100m",
        },
      },
      thresholds,
    };
  }

  if (scenario === "all") {
    let scenarios = {};
    for (const [key, cfg] of Object.entries(PT_RAMPED)) {
      Object.assign(scenarios, rampedScenario(key, cfg));
    }
    scenarios.burst_10 = {
      executor: "per-vu-iterations",
      vus: 10,
      iterations: 1,
      maxDuration: "5m",
      startTime: "1300s",
    };
    return { scenarios, thresholds };
  }

  const cfg = PT_RAMPED[scenario];
  if (!cfg) {
    throw new Error(
      `unknown SCENARIO=${scenario}; use baseline|low|moderate|high|peak|burst|all`,
    );
  }
  return { scenarios: rampedScenario(scenario, cfg), thresholds };
}

export const options = buildOptions();

export function setup() {
  const res = http.get(`${baseUrl}/`);
  check(res, { "health ok": (r) => r.status === 200 });
  console.log(
    `target=${baseUrl}/ocr image=${imagePath} (${imageB64.length} b64 chars) scenario=${scenario}`,
  );
}

export default function () {
  const res = http.post(`${baseUrl}/ocr`, payload, {
    headers: { "Content-Type": "application/json" },
    timeout: "120s",
    tags: { scenario },
  });

  reqTotal.add(1);
  if (res.error || res.status === 0) {
    reqTransportErr.add(1);
  } else if (res.status !== 200) {
    reqBadStatus.add(1, { status: String(res.status) });
  } else {
    reqOk.add(1);
  }

  let body = {};
  try {
    body = res.json();
  } catch (_) {
    // non-json response
  }

  const ms = res.timings.duration;
  ocrDuration.add(ms);

  // Queue detection: blocked + connecting + tls_handshaking = time before server sees the request.
  // waiting = server processing (TTFB minus overhead).
  // A growing gap between duration and waiting signals queuing.
  const overhead = res.timings.blocked + res.timings.connecting + res.timings.tls_handshaking + res.timings.sending;
  queueTime.add(overhead);
  serverTime.add(res.timings.waiting);

  const contentOk = body.content_ok === true;
  contentOkRate.add(contentOk);

  const withinSla = ms <= SLA_MS;
  slaPassRate.add(withinSla);
  if (!withinSla) {
    slaBreaches.add(1);
  }

  check(res, {
    "status 200": (r) => r.status === 200,
    content_ok: () => contentOk,
    "within 3s SLA": () => withinSla,
  });
}

export function handleSummary(data) {
  const v = (m, k) => data.metrics[m]?.values?.[k] ?? 0;
  const avg = v("ocr_duration", "avg");
  const p95 = v("ocr_duration", "p(95)");
  const slaRate = v("sla_pass_rate", "rate");
  const rps = v("http_reqs", "rate");

  const total = v("req_total", "count");
  const ok = v("req_ok", "count");
  const badStatus = v("req_bad_status", "count");
  const transport = v("req_transport_err", "count");
  const failed = badStatus + transport;
  const errRate = total ? failed / total : 0;
  const httpFailRate = v("http_req_failed", "rate");

  const pass =
    avg <= SLA_MS &&
    errRate <= MAX_FAIL_RATE &&
    (MIN_TPS <= 0 || rps >= MIN_TPS);

  const qAvg = v("queue_time", "avg");
  const qP95 = v("queue_time", "p(95)");
  const srvAvg = v("server_time", "avg");
  const srvP95 = v("server_time", "p(95)");
  const p99 = v("ocr_duration", "p(99)");

  const lines = [
    "",
    `=== PT SLA CHECK (gates: avg ≤ ${SLA_MS}ms, errors ≤ ${(MAX_FAIL_RATE * 100).toFixed(0)}%, TPS ≥ ${MIN_TPS || "n/a"}) ===`,
    `  scenario:     ${scenario}`,
    `  avg latency:  ${avg.toFixed(0)} ms`,
    `  p95:          ${p95.toFixed(0)} ms`,
    `  p99:          ${p99.toFixed(0)} ms`,
    `  throughput:   ${rps.toFixed(2)} req/s`,
    `  within SLA:   ${(slaRate * 100).toFixed(1)}%`,
    "  --- queue vs server time ---",
    `  queue (avg):      ${qAvg.toFixed(0)} ms   (blocked+connect+tls+send)`,
    `  queue (p95):      ${qP95.toFixed(0)} ms`,
    `  server (avg):     ${srvAvg.toFixed(0)} ms   (TTFB/waiting)`,
    `  server (p95):     ${srvP95.toFixed(0)} ms`,
    `  queue ratio:      ${avg > 0 ? ((qAvg / avg) * 100).toFixed(1) : "0"}%   (>20% = bottleneck)`,
    "  --- error breakdown ---",
    `  requests:     ${total.toFixed(0)} total`,
    `  ok (200):     ${ok.toFixed(0)}`,
    `  bad status:   ${badStatus.toFixed(0)} (non-200 responses)`,
    `  transport/timeout: ${transport.toFixed(0)}`,
    `  error rate:   ${(errRate * 100).toFixed(1)}%  (k6 http_req_failed: ${(httpFailRate * 100).toFixed(1)}%)`,
    `  PT SLA pass:  ${pass ? "YES" : "NO"}`,
    "",
  ];
  return { stdout: lines.join("\n") };
}
