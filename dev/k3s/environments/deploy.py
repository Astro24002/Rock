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


def smoke(ns):
    base = f'http://rock-server.{ns}.svc'
    assets = set()
    for path in ['/healthz', '/readyz', '/login', '/workbench', '/runtime', '/projects']:
        body = get(base + path, timeout=8)
        if not path.endswith('z'):
            check(b'<html' in body.lower(), 'Expected HTML: ' + path)
            assets.update(re.findall(r'(?:src|href)="(/[^"?]+\.(?:js|css))', body.decode()))
    check(assets, 'No embedded web assets')
    for path in assets:
        with urllib.request.urlopen(base + path, timeout=8) as response:
            mime = 'javascript' if path.endswith('.js') else 'text/css'
            check(mime in response.headers.get_content_type() and response.read(1), 'Bad asset: ' + path)
    try:
        get(base + '/v1/me', timeout=8)
    except urllib.error.HTTPError as error:
        check(error.code == 401, f'Unexpected anonymous session status {error.code}')
    else:
        raise RuntimeError('Anonymous session unexpectedly allowed')
    print(f'{ns}: health, readiness, 4 pages, {len(assets)} assets, anonymous 401 OK')


def main():
    ns = os.environ['TARGET']
    check(ns in ('rock-test', 'rock-staging'), 'Invalid target')
    helm = ['helm', '-n', ns]
    rows = json.loads(output(*helm, 'list', '--all', '--filter', '^rock$', '-o', 'json'))
    previous = rows[0]['app_version'] if rows else None
    if ns == 'rock-staging':
        version = next_rc(previous)
        if rows and rows[0]['status'] != 'deployed':
            version = previous  # Retry failed Helm revisions before taking another RC.
        if not version:
            print('No newer RC:', previous)
            smoke(ns)
            return
        chart, repo, digest = published(version)
        origin = 'http://localhost:18095'
    else:
        chart, repo, digest = '/candidate/rock.tgz', DEV_IMAGE, os.environ['DEV_DIGEST']
        origin = 'http://127.0.0.1:18094'
    check(re.fullmatch('sha256:[a-f0-9]{64}', digest), 'Invalid image digest')
    print('Deploying', ns, chart, repo, digest)
    # Preserve the old mount across the first upgrade only. A fresh managed
    # installation must not acquire a policy from a leftover ConfigMap.
    schema = re.search(r'rock\.dev/database-schema:\s*"?(\d+)', output('helm', 'show', 'chart', chart))
    legacy = ['--set', 'resourcePolicyConfigMap=rock-resources']
    if schema and int(schema[1]) >= 55:
        legacy = []
        if previous:
            values = json.loads(output(*helm, 'get', 'values', 'rock', '-o', 'json')) or {}
            imported = rows[0]['status'] == 'deployed' and values.get('namespacePolicyImported')
            if values.get('resourcePolicyConfigMap') and not imported:
                check(values['resourcePolicyConfigMap'] == 'rock-resources', 'Unexpected legacy policy')
                legacy = ['--set', 'resourcePolicyConfigMap=rock-resources,namespacePolicyImported=true']
    subprocess.run([*helm, 'upgrade', '--install', 'rock', chart, '--reset-values',
                    '--wait', '--timeout', '7m', '--history-max', '10',
                    '--set-string', f'publicOrigin={origin},image.repository={repo},image.digest={digest}',
                    # This restricted installer cannot bind admin. grant.sh owns its test reader.
                    '--set', 'rbac.create=false', *legacy,
                    '--set', 'bootstrap.enabled=' + ('false' if previous else 'true')], check=True)
    for attempt in range(6):
        try:
            smoke(ns)
            return
        except (OSError, RuntimeError):
            if attempt == 5:
                raise
            time.sleep(3)


if __name__ == '__main__':
    main()
