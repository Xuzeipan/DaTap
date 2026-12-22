// Offline analysis of timing observations only. No device or key identifiers.
import { readFileSync } from 'node:fs';
const groups = new Map();
const [header, ...rows] = readFileSync(process.argv[2], 'utf8').trim().split(/\r?\n/);
if (header !== 'direction,source_hz,metric,value') throw Error('Invalid header');
for (const [i,line] of rows.entries()) {
  const [direction,hz,metric,value,...extra] = line.split(',');
  if (extra.length || !['mac-win','win-mac'].includes(direction) ||
      !['0','60','90','125','250'].includes(hz) ||
      !['discover_ms','connect_ms','switch_ms','wake_ms','input_ms','rtt_ms','gap_ms','frames_s'].includes(metric) ||
      !value?.trim() || !Number.isFinite(Number(value)) || Number(value)<0)
    throw Error('Invalid observation at row '+(i+2));
  const key = [direction,hz,metric].join(',');
  if (!groups.has(key)) groups.set(key,[]);
  groups.get(key).push(Number(value));
}
console.log('direction,source_hz,metric,n,min,p50,p95,p99,max,p95_minus_p50');
for (const [key, samples] of groups) {
  samples.sort((a,b)=>a-b);
  const n=samples.length;
  const percentile = p=>samples[Math.ceil(n*p)-1];
  console.log([key,n,samples[0],percentile(.5),percentile(.95),percentile(.99),
    samples[n-1],(percentile(.95)-percentile(.5)).toFixed(2)].join(','));
}
