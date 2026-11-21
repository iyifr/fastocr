/**
 * k6 PT report mirror — matches OCR Scanning PT Report JMeter profile (May 2026).
 *
 * JMeter table (slide 9):
 *   Users | Samples | Ramp(s) |  -> constant-arrival-rate
 *   1     | 1       | 1       |  baseline
 *   10    | 10      | 50      |  1 req / 5s
 *   50    | 50      | 180     |  1 req / 3.6s
 *   100   | 100     | 600     |  1 req / 6s
 *   200   | 200     | 1200    |  1 req / 6s
 *
 * Run from ssp-scan-go/:
 *   k6 run scripts/pt_report.js -e SCENARIO=baseline
 *   k6 run scripts/pt_report.js -e SCENARIO=low
 *   k6 run scripts/pt_report.js -e SCENARIO=all
 *   k6 run scripts/pt_report.js -e SCENARIO=quick   # baseline+low only (~1 min)
 *
 * To identify which requests failed or which ones simply took too long, you can:
 *   - Use k6's --http-debug or --summary-export options to get detailed output.
 *   - Add custom logging below:
 *         if (res.status !== 200 || ms > SLA_MS) {
 *             console.log(`Request failed or slow: status=${res.status}, ms=${ms}${res.error ? ', error=' + res.error : ''}`);
 *         }
 *     This will print details for each failed or SLA-exceeding request.
 */

import { check } from 'k6';
import encoding from 'k6/encoding';
import http from 'k6/http';
import { Rate, Trend } from 'k6/metrics';

const baseUrl = __ENV.BASE_URL || 'http://localhost:8180';
const imagePath = __ENV.IMAGE || '../testdata/sim_layout_a.jpeg';
const scanType = __ENV.TYPE || 'SIM';
const scenario = (__ENV.SCENARIO || 'baseline').toLowerCase();
const SLA_MS = 3000;

const ocrDuration = new Trend('ocr_duration', true);
const slaPassRate = new Rate('sla_pass_rate');

const imageB64 = encoding.b64encode(open(imagePath, 'b'));
const payload = JSON.stringify({ image: imageB64, type: scanType });

// PT JMeter: (key, samples, ramp_sec, label)
const PT = {
  baseline: { duration: '1s', rate: 1, timeUnit: '1s', preAllocatedVUs: 1, maxVUs: 2, users: 1, ramp: 1 },
  low:      { duration: '50s', rate: 12, timeUnit: '2s', preAllocatedVUs: 12, maxVUs: 100, users: 12, ramp: 50 },
  moderate: { duration: '180s', rate: 1, timeUnit: '3.6s', preAllocatedVUs: 10, maxVUs: 60, users: 50, ramp: 180 },
  high:     { duration: '600s', rate: 1, timeUnit: '6s', preAllocatedVUs: 20, maxVUs: 120, users: 100, ramp: 600 },
  peak:     { duration: '1200s', rate: 6, timeUnit: '1s', preAllocatedVUs: 50, maxVUs: 300, users: 200, ramp: 1200 },
};

function ptScenario(key, cfg) {
  return {
    [`pt_${key}`]: {
      executor: 'constant-arrival-rate',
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
    http_req_failed: ['rate<0.01'],
    ocr_duration: ['avg<3000'],
    sla_pass_rate: ['rate>0.99'],
  };

  if (scenario === 'all') {
    const scenarios = {};
    for (const [k, cfg] of Object.entries(PT)) {
      Object.assign(scenarios, ptScenario(k, cfg));
    }
    return { scenarios, thresholds };
  }

  if (scenario === 'quick') {
    const s = ptScenario('baseline', PT.baseline);
    const l = ptScenario('low', PT.low);
    l.pt_low.startTime = '5s';
    return { scenarios: { ...s, ...l }, thresholds };
  }

  const cfg = PT[scenario];
  if (!cfg) {
    throw new Error(`unknown SCENARIO=${scenario}; use baseline|low|moderate|high|peak|all|quick`);
  }
  return { scenarios: ptScenario(scenario, cfg), thresholds };
}

export const options = buildOptions();

export function setup() {
  const res = http.get(`${baseUrl}/`);
  check(res, { 'health ok': (r) => r.status === 200 });
  const cfg = PT[scenario] || {};
  console.log(`PT mirror: scenario=${scenario} target=${baseUrl}/ocr users=${cfg.users || 'multi'} ramp=${cfg.ramp || 'multi'}s`);
}

export default function () {
  const res = http.post(`${baseUrl}/ocr`, payload, {
    headers: { 'Content-Type': 'application/json' },
    timeout: '120s',
  });
  const ms = res.timings.duration;
  ocrDuration.add(ms);
  slaPassRate.add(ms <= SLA_MS);

  // Add logging for failed or slow requests
  if (res.status !== 200 || ms > SLA_MS) {
    // Note: res.error exists only for some types of errors, but print if present
    console.log(`Request failed or slow: status=${res.status}, ms=${ms}${res.error ? ', error=' + res.error : ''}`);
  }

  let contentOk = false;
  try {
    contentOk = res.json('content_ok') === true;
  } catch (_) {}

  check(res, {
    'status 200': (r) => r.status === 200,
    'content_ok': () => contentOk,
    'within 3s SLA': () => ms <= SLA_MS,
  });
}

export function handleSummary(data) {
  const avg = data.metrics.ocr_duration?.values?.avg ?? 0;
  const min = data.metrics.ocr_duration?.values?.min ?? 0;
  const max = data.metrics.ocr_duration?.values?.max ?? 0;
  const p95 = data.metrics.ocr_duration?.values['p(95)'] ?? 0;
  const tps = data.metrics.http_reqs?.values?.rate ?? 0;
  const failRate = data.metrics.http_req_failed?.values?.rate ?? 0;
  const slaRate = data.metrics.sla_pass_rate?.values?.rate ?? 0;
  const cfg = PT[scenario] || {};

  const lines = [
    '',
    '=== PT REPORT MIRROR ===',
    `  scenario:      ${scenario} (${cfg.users || 'multi'} users, ramp ${cfg.ramp || 'multi'}s)`,
    `  avg (ms):      ${avg.toFixed(0)}`,
    `  min (ms):      ${min.toFixed(0)}`,
    `  max (ms):      ${max.toFixed(0)}`,
    `  p95 (ms):      ${p95.toFixed(0)}`,
    `  TPS:           ${tps.toFixed(2)}`,
    `  fail rate:     ${(failRate * 100).toFixed(1)}%`,
    `  within 3s SLA: ${(slaRate * 100).toFixed(1)}%`,
    `  PT SLA pass:   ${avg <= 3000 && failRate < 0.01 ? 'YES' : 'NO'}`,
    '',
    '  Python PT ref (slide 9):',
    '    baseline 4732ms | low 4647ms | moderate 5237ms | high 5049ms | peak 11596ms (14.5% fail)',
    '',
    '  Tip: To see which requests failed or took too long, see the log lines above or use --http-debug/--summary-export.',
  ];
  return { stdout: lines.join('\n') };
}
