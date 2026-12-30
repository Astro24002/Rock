"""Single-node Rock acceptance runner. No GitHub token or local checkout in staging."""
import hashlib
import json
import os
import re
import subprocess
import tarfile
import time
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET
from pathlib import Path

RELEASES = 'https://github.com/Astro24002/Rock/releases'
IMAGE = 'ghcr.io/astro24002/rock-server'
CHART = 'oci://ghcr.io/astro24002/charts/rock'
DEV_IMAGE = 'localhost:15002/rock-dev/rock-server'
RC = re.compile(r'([0-9]+)\.([0-9]+)\.([0-9]+)-rc\.([1-9][0-9]*)')


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def get(url, timeout=45):
    with urllib.request.urlopen(url, timeout=timeout) as response:
        return response.read()


def version_key(version):
    match = RC.fullmatch(version)
    check(match, f'Not a Rock RC: {version}')
    return tuple(map(int, match.groups()))


def next_rc(installed):
    feed = ET.fromstring(get(RELEASES + '.atom'))
    prefix = RELEASES + '/tag/v'
    versions = [link.get('href', '').removeprefix(prefix)
                for link in feed.findall('{*}entry/{*}link')
                if link.get('href', '').startswith(prefix)]
    # A long outage can place our cursor outside the Atom feed. Never skip the gap.
    if installed and installed not in versions:
        versions = []
        for page in range(1, 21):
            entries = json.loads(get('https://api.github.com/repos/Astro24002/Rock/releases'
                                     f'?per_page=100&page={page}'))
            versions.extend(r['tag_name'].removeprefix('v') for r in entries if r['prerelease'])
            if installed in versions or not entries:
                break
        check(installed in versions, 'Current RC no longer in GitHub Releases; inspect manually')
    candidates = sorted((v for v in versions if RC.fullmatch(v)), key=version_key)
    check(candidates, 'No published RC found')
    if not installed:
        return candidates[-1]
    return next((v for v in candidates if version_key(v) > version_key(installed)), None)


def published(version):
    base = f'{RELEASES}/download/v{version}/'
    sums = {name: digest for digest, name in
            (line.split() for line in get(base + 'SHA256SUMS').decode().splitlines())}
    chart = f'rock-{version}.tgz'
    archive = f'rock-server-{version}-linux-amd64.tar.gz'
    # Pull the public OCI package as a user would; match the GitHub attachment.
    subprocess.run(['helm', 'pull', CHART, '--version', version], check=True)
    check(hashlib.sha256(Path(chart).read_bytes()).hexdigest() == sums[chart], 'Chart mismatch')
    digest = output('crane', 'digest', f'{IMAGE}:{version}')
    ref = f'{IMAGE}@{digest}'
    config = json.loads(output('crane', 'manifest', ref))['config']['digest']
    with urllib.request.urlopen(base + archive, timeout=120) as response, open(archive, 'wb') as dest:
        while chunk := response.read(1024 * 1024):
            dest.write(chunk)
    with open(archive, 'rb') as stream:
        check(hashlib.file_digest(stream, 'sha256').hexdigest() == sums[archive], 'Image archive mismatch')
    with tarfile.open(archive) as tar:
        path = json.load(tar.extractfile('manifest.json'))[0]['Config']
        data = tar.extractfile(path).read()
        check('sha256:' + hashlib.sha256(data).hexdigest() == config, 'GHCR vs Release image mismatch')
        labels = json.loads(data)['config']['Labels']
        check(labels['org.opencontainers.image.source'] == RELEASES.removesuffix('/releases'), 'Unexpected image source')
        print('Verified GitHub assets and GHCR:', version, labels['org.opencontainers.image.revision'], digest)
    return chart, IMAGE, digest


def smoke(ns, version, base=None):
    base = base or f'http://rock-server.{ns}.svc'
    assets = set()
    pages = ['/login', '/workbench', '/runtime', '/projects']
    private = ['/v1/me']
    schema = r5_schema(version)
    if schema is not None:
        pages.extend(['/admin/environment-types', '/admin/reclaims', '/runtime/resources'])
        private.append('/v1/admin/environment-types')
        if version != '0.5.0-rc.1':
            pages.append('/admin/namespaces')
            private.append('/v1/admin/namespaces')
        if schema >= 66:
            pages.append('/admin/registries')
            private.append('/v1/admin/platform-registries')
        if schema == 66:
            pages.append('/admin/artifacts')
        if version in ('0.5.0-rc.4', '0.5.0', '0.6.0-dev.1', '0.6.0-dev.2', '0.6.0-dev.3', '0.6.0-rc.1', '0.6.0-rc.2', '0.6.0-rc.3'):
            pages.extend(['/admin/settings', '/admin/settings/security',
                          '/admin/settings/retention', '/admin/settings/integrations'])
            private.append('/v1/admin/settings/security')
    for path in ['/healthz', '/readyz', *pages]:
        body = get(base + path, timeout=8)
        if path in pages:
            check(b'<html' in body.lower(), 'Expected HTML: ' + path)
            if path == '/admin/namespaces':
                check(b'id="platform-namespaces"' in body, 'Missing namespace management')
            if path == '/admin/artifacts':
                check(b'id="platform-artifacts"' in body, 'Missing platform inventory')
            if path.startswith('/admin/settings'):
                check(f'data-page="{path}"'.encode() in body, 'Missing settings page: ' + path)
            assets.update(re.findall(r'(?:src|href)="(/[^"?]+\.(?:js|css))', body.decode()))
    check(assets, 'No embedded web assets')
    for path in assets:
        with urllib.request.urlopen(base + path, timeout=8) as response:
            mime = 'javascript' if path.endswith('.js') else 'text/css'
            check(mime in response.headers.get_content_type() and response.read(1), 'Bad asset: ' + path)
    for path in private:
        try:
            get(base + path, timeout=8)
        except urllib.error.HTTPError as error:
            check(error.code == 401, f'{path}: unexpected anonymous status {error.code}')
        else:
            raise RuntimeError('Anonymous session unexpectedly allowed: ' + path)
    print(f'{ns} {version}: health, readiness, {len(pages)} pages, {len(assets)} assets, {len(private)} anonymous 401 OK')


def r5_schema(version):
    if version == '0.6.0-rc.3':
        return 73
    if version in ('0.6.0-dev.3', '0.6.0-rc.1', '0.6.0-rc.2'):
        return 72
    if version == '0.6.0-dev.2':
        return 71
    if version == '0.6.0-dev.1':
        return 69  # Source contracts only, still uses the RC.4 database.
    if not re.fullmatch(r'0\.5\.\d+(-(dev|rc)\.[1-9]\d*)?', version):
        return None
    # Keep published candidates pinned to their actual migration level.
    if version == '0.5.0-dev.4':
        return 66
    if version == '0.5.0-dev.5':
        return 67
    if version == '0.5.0-dev.6':
        return 68
    if version in ('0.5.0-dev.7', '0.5.0-rc.3', '0.5.0-rc.4', '0.5.0'):
        return 69
    return 64 if version in ('0.5.0-dev.1', '0.5.0-dev.2', '0.5.0-rc.1', '0.5.0-rc.2') else 65


def chart_settings(ns, row, chart, expected_version=None):
    # The runner has no YAML dependency. Read Helm's normalized top-level fields.
    metadata = output('helm', 'show', 'chart', chart)
    version = re.search(r'^version: (\S+)$', metadata, re.M)
    check(version and (not expected_version or version[1] == expected_version) and
          f'appVersion: {version[1]}' in metadata.splitlines(), 'Unexpected Chart or app version')
    version = version[1]
    check(version not in ('0.6.0-rc.2', '0.6.0-rc.3'), 'Use the PostgreSQL installation procedure, not the legacy MariaDB reset runner')
    match = re.search(r'^  rock\.dev/database-schema: "?(\d+)"?$', metadata, re.M)
    schema = int(match[1]) if match else 0
    check(schema == r5_schema(version) or
          (schema <= 58 and re.fullmatch(r'0\.[1-4]\..+', version)),
          'Unknown Chart/schema combination; review migration before deployment')
    values = {}
    if row:
        values = json.loads(output('helm', '-n', ns, 'get', 'values', 'rock', '--revision',
                                   str(row['revision']), '-o', 'json')) or {}
    approval = os.environ.get('ROCK_R5_PREFLIGHT', '')
    if schema >= 64:
        if approval:
            check(0 <= time.time() - int(os.environ.get('ROCK_R5_CHECKED_AT', '0')) < 1800,
                  'Expired R5 preflight; review and resubmit')
        # Only a completed run may advance the scheduled RC cursor without a
        # new handoff. A failed Helm revision may already have migrated the DB.
        if not row:
            check(approval == f'{ns}:fresh', 'R5 needs an empty-volume check via run.sh')
        else:
            check(row['status'] == 'deployed', 'Inspect failed/pending release and DB before R5 retry')
            check(not values.get('sourceSnapshots', {}).get('enabled'),
                  'Review sourceSnapshots before reset; upgrade with the matching source claim')
            check(not values.get('serviceAccountName') and not values.get('serviceAccount') and
                  not values.get('headlamp') and not values.get('rbac', {}).get('create'),
                  'Review custom SA, RBAC or Headlamp before R5 reset')
            policy = values.get('resourcePolicyConfigMap')
            check(not policy or (policy == 'rock-resources' and values.get('namespacePolicyImported') is True),
                  'Legacy namespace policy not imported; complete and verify import on schema 58')
            if 'localAcceptanceSchema' in values:
                installed = values['localAcceptanceSchema']
                check(type(installed) is int and installed == r5_schema(row['app_version']) and not approval,
                      'Unexpected R5 release, schema marker or approval')
                check(installed <= schema, 'Refusing R5 schema downgrade')
            else:
                check(row['app_version'].startswith('0.4.'), 'Expected a reviewed schema 58 release')
                prefix = f"{ns}:{row['revision']}:{version}:"
                check(approval.startswith(prefix) and re.fullmatch(r'[0-9a-f]{64}', approval[len(prefix):]),
                      f'R5 blocked: run.sh requires grant review and approved backup for {prefix}<sha256>')
        # Never forward retired values or persist the one-run approval.
        return ['--set', f'localAcceptanceSchema={schema}']

    check((not approval or (not row and approval == f'{ns}:fresh')) and 'localAcceptanceSchema' not in values and
          not (row and r5_schema(row['app_version']) is not None), 'Refusing stale R5 approval or downgrade')
    if schema < 55:
        return ['--set', 'resourcePolicyConfigMap=rock-resources']
    if values.get('resourcePolicyConfigMap') and not (
            row['status'] == 'deployed' and values.get('namespacePolicyImported') is True):
        check(values['resourcePolicyConfigMap'] == 'rock-resources', 'Unexpected legacy policy')
        return ['--set', 'resourcePolicyConfigMap=rock-resources,namespacePolicyImported=true']
    return []


def main():
    ns = os.environ['TARGET']
    check(ns in ('rock-test', 'rock-staging', 'rock-staging-r5'), 'Invalid target')
    helm = ['helm', '-n', ns]

    def release():
        rows = json.loads(output(*helm, 'list', '--all', '--filter', '^rock$', '-o', 'json'))
        check(isinstance(rows, list) and len(rows) <= 1, 'Unexpected Helm release list')
        if rows:
            check(rows[0]['app_version'] and rows[0]['revision'], 'Missing release identity')
        return rows[0] if rows else None

    row = release()
    previous = row['app_version'] if row else None
    version = None
    if ns in ('rock-staging', 'rock-staging-r5'):
        version = next_rc(previous)
        if row and row['status'] != 'deployed':
            version = previous  # Retry failed Helm revisions before taking another RC.
        if not version:
            check(not os.environ.get('ROCK_R5_PREFLIGHT'), 'No matching RC for R5 approval')
            print('No newer RC:', previous)
            smoke(ns, previous)
            return
        if ns == 'rock-staging-r5':
            check(version.startswith('0.5.'), 'Expected a published R5 candidate')
        chart, repo, digest = published(version)
        origin = 'http://localhost:18098' if ns == 'rock-staging-r5' else 'http://localhost:18095'
    else:
        chart, repo, digest = '/candidate/rock.tgz', DEV_IMAGE, os.environ['DEV_DIGEST']
        origin = 'http://127.0.0.1:18094'
    check(re.fullmatch('sha256:[a-f0-9]{64}', digest), 'Invalid image digest')
    settings = chart_settings(ns, row, chart, version)
    check(release() == row, 'Release changed during preflight; inspect before retrying')
    print('Deploying', ns, chart, repo, digest)
    action = ['upgrade', '--reset-values', '--history-max', '10'] if row else ['install']
    subprocess.run([*helm, *action, 'rock', chart, '--wait', '--timeout', '7m',
                    '--set-string', f'publicOrigin={origin},image.repository={repo},image.digest={digest}',
                    # The namespaced installer must never manage cluster RBAC.
                    '--set', 'rbac.create=false', *settings,
                    '--set', 'bootstrap.enabled=' + ('false' if previous else 'true')], check=True)
    for attempt in range(6):
        try:
            smoke(ns, release()['app_version'])
            return
        except (OSError, RuntimeError):
            if attempt == 5:
                raise
            time.sleep(3)


if __name__ == '__main__':
    main()
