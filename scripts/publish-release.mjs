import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { S3Client, HeadObjectCommand, GetObjectCommand, PutObjectCommand } from '@aws-sdk/client-s3';
import { assert, versions, collectRelease, base, endpoint, region, bucket, sha } from './release-lib.mjs';

export async function publishRelease(release, store, readPublic) {
  const { manifest, objects } = release;
  assert(Object.keys(manifest.platforms).sort().join(',') === 'darwin-aarch64,darwin-x86_64,windows-x86_64', 'Incomplete platform manifest');
  const previous = await store.latest();
  if (previous) {
    const old = JSON.parse(previous.body).version;
    assert(/^\d+\.\d+\.\d+$/.test(old), 'Existing stable manifest has invalid version');
    const compare = manifest.version.split('.').map(Number).reduce((result, n, i) => result || Math.sign(n - Number(old.split('.')[i])), 0);
    assert(compare > 0, 'Stable release must advance the existing version');
  }
  for (const object of objects) {
    const bytes = readFileSync(object.file);
    assert(sha(bytes) === object.sha256, 'Artifact changed after validation');
    if (await store.exists(object.key)) {
      const remote = await store.read(object.key);
      assert(sha(remote) === object.sha256, `Immutable object already exists with different bytes: ${object.key}`);
    } else {
      await store.put(object.key, bytes, 'public, max-age=31536000, immutable', { ifNoneMatch: '*' });
    }
    assert(sha(await store.read(object.key)) === object.sha256, `S3 verification failed: ${object.key}`);
    assert(sha(await readPublic(`${base}/${object.key}`)) === object.sha256, `Public verification failed: ${object.key}`);
  }
  const body = Buffer.from(`${JSON.stringify(manifest, null, 2)}\n`);
  await store.put('stable/latest.json', body, 'public, max-age=60, must-revalidate', previous ? { ifMatch: previous.etag } : { ifNoneMatch: '*' });
  assert(sha(await readPublic(`${base}/stable/latest.json`)) === sha(body), 'Manifest was written but public verification failed; inspect object/cache before retrying');
}
function s3Store() {
  const accessKeyId = process.env.AWS_ACCESS_KEY_ID;
  const secretAccessKey = process.env.AWS_SECRET_ACCESS_KEY;
  assert(accessKeyId && secretAccessKey, 'Missing AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY; no cloud credentials were read from disk');
  const client = new S3Client({ endpoint, region, forcePathStyle: true, credentials: { accessKeyId, secretAccessKey, sessionToken: process.env.AWS_SESSION_TOKEN }, requestChecksumCalculation: 'WHEN_REQUIRED', responseChecksumValidation: 'WHEN_REQUIRED' });
  const get = (Key) => client.send(new GetObjectCommand({ Bucket: bucket, Key }));
  const notFound = (error) => error.$metadata?.httpStatusCode === 404 || error.name === 'NoSuchKey';
  return {
    async latest() {
      try { const response = await get('stable/latest.json'); assert(response.ETag, 'Manifest ETag required for conditional publication'); return { body: await response.Body.transformToString(), etag: response.ETag }; }
      catch (error) { if (notFound(error)) return null; throw error; }
    },
    async exists(Key) {
      try { await client.send(new HeadObjectCommand({ Bucket: bucket, Key })); return true; }
      catch (error) { if (notFound(error)) return false; throw error; }
    },
    async read(Key) { return Buffer.from(await (await get(Key)).Body.transformToByteArray()); },
    async put(Key, Body, CacheControl, condition) {
      await client.send(new PutObjectCommand({ Bucket: bucket, Key, Body, CacheControl, ContentType: Key.endsWith('.json') ? 'application/json' : 'application/octet-stream', IfMatch: condition.ifMatch, IfNoneMatch: condition.ifNoneMatch }));
    },
  };
}
async function main() {
  const args = process.argv.slice(2);
  assert(args.length === 2 && ['--dry-run', '--upload'].includes(args[0]), 'Usage: publish-release.mjs <--dry-run|--upload> <notes.md>');
  const { version } = versions();
  const root = resolve('releases', version);
  const release = collectRelease(root, readFileSync(args[1], 'utf8'));
  writeFileSync(resolve(root, 'latest.json'), `${JSON.stringify(release.manifest, null, 2)}\n`);
  console.log(`Validated ${release.objects.length} objects for ${version}. Target: ${base}/stable/latest.json`);
  if (args[0] === '--dry-run') { console.log('Dry-run: no credentials accessed, no network writes.'); return; }
  await publishRelease(release, s3Store(), async (url) => {
    const response = await fetch(url, { headers: { 'Cache-Control': 'no-cache' }, signal: AbortSignal.timeout(120000) });
    assert(response.ok, `Anonymous GET rejected (${response.status}): ${url}`);
    return Buffer.from(await response.arrayBuffer());
  });
  console.log('All objects verified through S3 and anonymous public GET; stable/latest.json published last.');
}
if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((error) => { console.error(`Release failed: ${error.name ?? 'Error'}: ${error.message}`); process.exitCode = 1; });
}
