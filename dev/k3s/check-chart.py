"""Render the candidate and optional historical baselines without cluster access."""
import hashlib
import json
import os
import re
import subprocess
import sys
from functools import lru_cache

import yaml

from environments.deploy import r5_schema

HELM = os.getenv('HELM', 'helm')
HEADLAMP_IMAGE = ('ghcr.io/headlamp-k8s/headlamp@sha256:'
                  '184b32c5df4ee137cd250dc9a8a70749bc4849b772f2842a56f44480500c43da')
ENABLE = 'headlamp.enabled=true,headlamp.trustedUsersOnly=true,headlamp.existingSecret=trial-credential'


@lru_cache(maxsize=None)
def metadata(chart):
    info = yaml.safe_load(subprocess.check_output([HELM, 'show', 'chart', chart], text=True))
    assert info['version'] == info['appVersion']
    version = info['version']
    if version.startswith(('0.5.', '0.6.')):
        schema = r5_schema(version)
        assert schema is not None and info['annotations']['rock.dev/database-schema'] == str(schema), (version, schema)
    return info


def render(path, *values, name='rock', namespace='trial', reject=False):
    cmd = [HELM, 'template', name, path, '--namespace', namespace]
    if not builtin:
        cmd.extend(['--set', 'bootstrap.enabled=true'])
    for value in values:
        cmd.extend(['--set', value])
    result = subprocess.run(cmd, text=True, capture_output=True)
    if reject:
        assert result.returncode != 0, values
        return result.stderr
    assert not result.returncode, result.stderr
    current = r5_schema(metadata(path)['version']) is not None
    if current:
        # Helm's PVC retention annotation is unrelated to the retired policy volume.
        manifest = result.stdout.lower().replace('helm.sh/resource-policy: keep', '')
        for retired in ('headlamp', 'rock_resource_policy_file', 'resource-policy', 'namespaces.json'):
            assert retired not in manifest, retired
    objects = {}
    for doc in yaml.safe_load_all(result.stdout):
        if not doc:
            continue
        key = doc['kind'], doc['metadata']['name']
        assert key not in objects, key
        if key[1].endswith('-headlamp'):
            assert doc['metadata']['namespace'] == 'trial'
        if not current:
            assert key[0] != 'ClusterRoleBinding', key
        keep_metadata = key[0] in ('RoleBinding', 'ClusterRole', 'ClusterRoleBinding', 'ServiceAccount',
                                   'PersistentVolumeClaim')
        objects[key] = doc if keep_metadata or key[0] == 'ConfigMap' else doc.get('spec', {})
    return objects


def check_server_binding(objects, server='rock-server'):
    key = ('RoleBinding', f'{server}-admin')
    assert {k for k in objects if k[0].endswith(('Role', 'RoleBinding'))} == {key}
    binding = objects[key]
    assert binding['metadata']['namespace'] == 'trial'
    assert binding['roleRef'] == {'apiGroup': 'rbac.authorization.k8s.io', 'kind': 'ClusterRole', 'name': 'admin'}
    assert binding['subjects'] == [{'kind': 'ServiceAccount', 'name': server, 'namespace': 'trial'}]
    assert ('ServiceAccount', server) in objects
    assert objects['Deployment', server]['template']['spec']['serviceAccountName'] == server
    return key


def check_cluster_binding(objects, release='rock', namespace='trial', server='rock-server',
                          account=None, external_sa=False, inventory=()):
    account = account or server
    template = objects['Deployment', server]['template']
    pod = template['spec']
    container, = pod['containers']
    assert template['metadata']['annotations']['kubectl.kubernetes.io/default-container'] == container['name']
    assert pod['serviceAccountName'] == pod['serviceAccount'] == account
    assert pod['automountServiceAccountToken'] is False
    if external_sa:
        assert not any(kind == 'ServiceAccount' for kind, _ in objects)
    else:
        sa = objects['ServiceAccount', account]
        assert sa['metadata']['namespace'] == namespace and sa['automountServiceAccountToken'] is False

    prefix = f'{namespace}-{release}'[:47].removesuffix('-')
    suffix = hashlib.sha256(f'{namespace}/{release}'.encode()).hexdigest()[:14]
    name = f'{prefix}-{suffix}'
    keys = {('ClusterRole', name), ('ClusterRoleBinding', name)}
    assert {k for k in objects if k[0].endswith(('Role', 'RoleBinding'))} == keys
    role = objects['ClusterRole', name]
    binding = objects['ClusterRoleBinding', name]
    assert all('namespace' not in objects[k]['metadata'] for k in keys)
    assert binding['roleRef'] == {'apiGroup': 'rbac.authorization.k8s.io', 'kind': 'ClusterRole', 'name': name}
    assert binding['subjects'] == [{'kind': 'ServiceAccount', 'name': account, 'namespace': namespace}]

    # Compare effective permissions independently of how rules are grouped.
    assert 'aggregationRule' not in role
    grants = {}
    for rule in role['rules']:
        assert set(rule) == {'apiGroups', 'resources', 'verbs'}, rule
        for group in rule['apiGroups']:
            for resource in rule['resources']:
                grants.setdefault((group, resource), set()).update(rule['verbs'])
    read = 'get list watch'
    create = read + ' create'
    patch = create + ' patch'
    before_namespace_list = template['metadata']['labels']['app.kubernetes.io/version'] in ('0.5.0-dev.1', '0.5.0-rc.1')
    rules = [
        ('', 'namespaces', 'get create delete' if before_namespace_list else 'get list create delete'),
        ('authorization.k8s.io', 'selfsubjectaccessreviews', 'create'),
        ('', 'pods/log', 'get'),
        ('', 'pods endpoints events serviceaccounts', read),
        ('', 'persistentvolumeclaims configmaps', create),
        ('', 'services', patch),
        ('apps', 'deployments', patch),
        ('apps', 'replicasets', read),
        ('apps', 'daemonsets statefulsets', create),
        ('batch', 'jobs cronjobs', create),
        ('networking.k8s.io', 'ingresses', patch),
        ('networking.k8s.io', 'ingressclasses networkpolicies', 'get list'),
        ('discovery.k8s.io', 'endpointslices', read),
        ('autoscaling', 'horizontalpodautoscalers', read),
        ('policy', 'poddisruptionbudgets', 'get list'),
        ('metrics.k8s.io', 'pods', 'get list'),
        ('', 'limitranges podtemplates replicationcontrollers resourcequotas', 'list'),
        ('apps', 'controllerrevisions', 'list'),
        ('events.k8s.io', 'events', 'list'),
        ('coordination.k8s.io', 'leases', 'list'),
        ('certificates.k8s.io', 'podcertificaterequests', 'list'),
        ('resource.k8s.io', 'resourceclaims resourceclaimtemplates', 'list'),
        ('storage.k8s.io', 'csistoragecapacities', 'list'),
        ('rbac.authorization.k8s.io', 'roles rolebindings', 'list'),
        *inventory,
    ]
    allowed = {(group, resource): set(verbs.split())
               for group, resources, verbs in rules for resource in resources.split()}
    assert grants == allowed, {k: (grants.get(k), allowed.get(k)) for k in grants.keys() | allowed.keys()
                               if grants.get(k) != allowed.get(k)}
    return keys


def check_source_snapshots(chart, fresh):
    enabled = 'sourceSnapshots.enabled=true'
    generated = 'rock-source-snapshots'
    for options in ([], external):
        disabled = render(chart, *options) if not options else fresh
        assert not any(kind == 'PersistentVolumeClaim' for kind, _ in disabled)
        assert 'ROCK_SOURCE_ROOT' not in str(disabled) and 'source-snapshots' not in str(disabled)
        for existing in ('', 'restored-source'):
            objects = render(chart, *options, enabled, 'sourceSnapshots.existingClaim=' + existing)
            claims = [obj for (kind, _), obj in objects.items() if kind == 'PersistentVolumeClaim']
            if existing:
                assert not claims
            else:
                claim, = claims
                assert claim['metadata']['name'] == generated and claim['metadata']['namespace'] == 'trial'
                assert claim['metadata']['annotations']['helm.sh/resource-policy'] == 'keep'
                assert claim['spec']['accessModes'] == ['ReadWriteOnce']
                assert claim['spec']['resources']['requests']['storage'] == '5Gi'
            deployment = objects['Deployment', 'rock-server']
            assert deployment['replicas'] == 1 and deployment['strategy'] == {'type': 'Recreate'}
            pod = deployment['template']['spec']
            server, = pod['containers']
            path = '/var/lib/rock/sources'
            assert {'name': 'ROCK_SOURCE_ROOT', 'value': path} in server['env']
            assert {'name': 'source-snapshots', 'mountPath': path} in server['volumeMounts']
            assert {'name': 'source-snapshots', 'persistentVolumeClaim': {
                'claimName': existing or generated}} in pod['volumes']
            assert not any(c.get('volumeMounts') for c in pod.get('initContainers', []))
            for key in disabled:
                if key[0] in ('Job', 'StatefulSet'):
                    assert objects[key] == disabled[key]
    larger = render(chart, enabled, 'sourceSnapshots.size=10Gi')
    assert larger['PersistentVolumeClaim', generated]['spec']['resources']['requests']['storage'] == '10Gi'
    for bad in ('sourceSnapshots.size=0Gi', 'sourceSnapshots.existingClaim=bad/name',
                'sourceSnapshots.existingClaim=data-rock-postgresql-0' if pg_only else 'sourceSnapshots.existingClaim=data-rock-mariadb-0', 'sourceSnapshots.replicas=2',
                'databaseRestore=true,bootstrap.enabled=false'):
        render(chart, enabled, bad, reject=True)


def check_postgresql(chart):
    options = [] if pg_only else ['mariadb.enabled=false', 'postgresql.enabled=true']
    pg = render(chart, *options, 'postgresql.service.ports.postgresql=5433')
    app = pg['Deployment', 'rock-server']['template']['spec']
    server, = app['containers']
    wait, migrate, bootstrap = app['initContainers']
    assert migrate['args'][:2] == ['-path', '/postgresql']
    assert 'postgres-password' not in str(app)
    for ctr in (server, wait, migrate, bootstrap):
        env = {v['name']: v for v in ctr['env']}
        assert env['PGPASSWORD']['valueFrom']['secretKeyRef'] == {'name': 'rock-postgresql-auth', 'key': 'password'}
        assert env['MIGRATION_URL' if ctr is migrate else 'ROCK_CONTROL_PLANE_DATABASE_DSN']['value'] == 'postgres://rock@rock-postgresql:5433/rock?sslmode=disable'
    db = pg['StatefulSet', 'rock-postgresql']
    assert db['selector'] == pg['NetworkPolicy', 'rock-postgresql']['podSelector']
    assert not db['template']['spec']['automountServiceAccountToken']
    assert db['volumeClaimTemplates'][0]['metadata']['annotations']['rock.dev/postgresql-major'] == '18'
    assert not any(kind == 'Job' for kind, _ in pg)
    restore = render(chart, *options, 'bootstrap.enabled=false,databaseRestore=true,postgresql.persistence.existingClaim=pg18')
    assert restore['Deployment', 'rock-server']['replicas'] == 0
    assert 'volumeClaimTemplates' not in restore['StatefulSet', 'rock-postgresql']
    ext = render(chart, 'postgresql.enabled=false' if pg_only else 'mariadb.enabled=false,externalDatabase.engine=postgresql')
    assert ext['Job', 'rock-migrate']['template']['spec']['containers'][0]['args'][1] == '/postgresql'
    assert ('StatefulSet', 'rock-postgresql') not in ext
    for bad in ('mariadb.enabled=true', 'postgresql.auth.username=postgres', 'postgresql.image.digest=latest',
                'postgresql.auth.existingSecret=rock-secret', 'postgresql.persistence.existingClaim=rock-source-snapshots'):
        render(chart, *options, bad, reject=True)


def check_object_storage(chart):
    client = ['sourceSnapshots.enabled=true', 'objectStorage.enabled=true',
              'objectStorage.existingSecret=rock-client']
    bundled = ['minio.enabled=true', 'minio.auth.existingSecret=rock-root',
               'minio.image.registry=registry.example.org', 'minio.image.repository=rock/minio',
               'minio.image.digest=sha256:' + 'a' * 64, 'minio.service.ports.api=9090']
    endpoint = 'https://s3.example.org'
    for options in (bundled, ['minio.enabled=false', 'objectStorage.endpoint=' + endpoint]):
        obj = render(chart, *client, *options)
        pod = obj['Deployment', 'rock-server']['template']['spec']
        assert 'rock-root' not in str(pod)
        assert 'ROCK_S3_' not in str(pod.get('initContainers'))
        assert {'name': 'source-snapshots', 'emptyDir': {'sizeLimit': '5Gi'}} in pod['volumes']
        assert ('PersistentVolumeClaim', 'rock-source-snapshots') not in obj
        env = {v['name']: v for v in pod['containers'][0]['env']}
        assert env['ROCK_S3_ENDPOINT']['value'] == ('http://rock-minio:9090' if options is bundled else endpoint)
        for key in ('access-key', 'secret-key'):
            assert env['ROCK_S3_' + key.upper().replace('-', '_')]['valueFrom']['secretKeyRef'] == {
                'name': 'rock-client', 'key': key}
        if options is not bundled:
            assert ('StatefulSet', 'rock-minio') not in obj
            continue
        server = obj['StatefulSet', 'rock-minio']
        assert server['volumeClaimTemplates'][0]['spec']['resources']['requests']['storage'] == '10Gi'
        assert not server['template']['spec']['automountServiceAccountToken']
        assert 'rock-root' in str(server) and 'rock-client' not in str(server)
        assert obj['Service', 'rock-minio']['ports'][0]['port'] == 9090
        assert obj['NetworkPolicy', 'rock-minio']['podSelector'] == server['selector']
    ci = ['ciStorage.enabled=true', 'ciStorage.existingSecret=rock-transfer',
          'dockerfilePilot.project=pilot', 'dockerfilePilot.builder=example.org/ci']
    obj = render(chart, *bundled, *ci, 'sourceSnapshots.enabled=true')
    assert ('PersistentVolumeClaim', 'rock-source-snapshots') in obj
    pod = obj['Deployment', 'rock-server']['template']['spec']
    assert 'rock-transfer' not in str(pod['initContainers'])
    env = {v['name']: v for v in pod['containers'][0]['env']}
    assert 'ROCK_S3_ENDPOINT' not in env
    assert env['ROCK_CI_S3_ENDPOINT']['value'] == 'http://rock-minio:9090'
    assert env['ROCK_CI_S3_ACCESS_KEY']['valueFrom']['secretKeyRef']['name'] == 'rock-transfer'
    assert obj['NetworkPolicy', 'rock-minio-ci']['podSelector']['matchLabels'] == {'rock.dev/step':'build','rock.dev/project-id':'pilot'}
    if 'pipelineTemplates' in defaults:
        assert not any(kind == 'WorkflowTemplate' for kind, name in obj)
        render(chart, 'pipelineTemplates.enabled=true', reject=True)
        installed = render(chart, *bundled, *ci, 'sourceSnapshots.enabled=true', 'pipelineTemplates.enabled=true')
        server = installed['Deployment', 'rock-server']['template']['spec']['containers'][0]
        pins = json.loads(next(e['value'] for e in server['env'] if e['name'] == 'ROCK_CI_TEMPLATE_HASHES'))
        assert len(pins) == 5
        for name, digest in pins.items():
            spec = installed['WorkflowTemplate', name]
            assert hashlib.sha256(json.dumps(spec, sort_keys=True, separators=(',', ':')).encode()).hexdigest() == digest
        pipeline = installed['WorkflowTemplate', 'rock-container-build-v1']
        assert pipeline['serviceAccountName'] == 'rock-workflow-executor' and not pipeline['automountServiceAccountToken']
        tasks = pipeline['templates'][0]['dag']['tasks']
        assert [t['name'] for t in tasks] == ['prepare', 'check', 'build', 'publish']
        for i, task in enumerate(tasks):
            ref = task['templateRef']
            component = installed['WorkflowTemplate', ref['name']]['templates'][0]
            assert ref['template'] == component['name'] == task['name']
            assert task.get('dependencies', []) == ([tasks[i-1]['name']] if i else [])
            secrets = [v['secret']['secretName'] for v in component.get('volumes', []) if 'secret' in v]
            assert secrets == {0: ['{{workflow.name}}-context'], 3: ['{{workflow.name}}-push']}.get(i, [])
    render(chart, *ci, 'minio.enabled=false', 'ciStorage.endpoint=' + endpoint)
    for bad in ('ciStorage.bucket=rock', 'ciStorage.existingSecret=rock-root', 'ciStorage.existingSecret=rock-client', 'ciStorage.existingSecret='):
        render(chart, *client, *bundled, *ci, bad, reject=True)
    restored = render(chart, *bundled, 'minio.persistence.existingClaim=restored-minio')
    assert 'volumeClaimTemplates' not in restored['StatefulSet', 'rock-minio']
    for bad in ('minio.image.digest=latest', 'minio.auth.existingSecret=rock-client',
                'minio.persistence.existingClaim=data-rock-postgresql-0' if pg_only else 'minio.persistence.existingClaim=data-rock-mariadb-0', 'objectStorage.endpoint=' + endpoint,
                'sourceSnapshots.existingClaim=old', 'objectStorage.existingSecret='):
        render(chart, *client, *bundled, bad, reject=True)
    render(chart, *client, 'minio.enabled=false', reject=True)


def check_rc2(chart):
    base = render(chart)
    assert {name for kind, name in base if kind == 'StatefulSet'} == {'rock-postgresql', 'rock-minio'}
    assert not any('argo-workflows' in name or 'workflow-executor' in name for _, name in base)
    assert 'mariadb' not in str(base).lower()
    assert 'rock-minio-admin' not in str(base['Deployment', 'rock-server'])
    image = base['StatefulSet', 'rock-minio']['template']['spec']['containers'][0]['image']
    assert base['StatefulSet', 'rock-minio']['template']['spec']['containers'][0]['command'] == ['minio']
    assert re.fullmatch(r'docker.io/cloudpirates/image-minio@sha256:[0-9a-f]{64}', image)
    assert {d['name']: d['version'] for d in meta['dependencies']}['argo-workflows'] == '2.0.22'
    enabled = render(chart, 'argo-workflows.enabled=true', 'rbac.create=false')
    legacy = candidate == '0.6.0-rc.2' and chart.endswith('.tgz') and 'nameOverride' not in defaults['argo-workflows']
    controller = 'rock-argo-workflows-workflow-controller' if legacy else 'rock-workflow-controller'
    assert {name for kind, name in enabled if kind == 'Deployment'} == {'rock-server', controller}
    assert not any(kind.startswith('Cluster') or kind == 'CustomResourceDefinition' for kind, _ in enabled)
    assert {name for kind, name in enabled if kind == 'ServiceAccount'} == {'rock-server', controller, 'rock-workflow-executor'}
    pod = enabled['Deployment', controller]['template']['spec']
    assert pod['serviceAccountName'] == controller and '--namespaced' in pod['containers'][0]['args']
    assert controller + '-configmap' in pod['containers'][0]['args']
    binding = enabled['RoleBinding', controller]
    assert binding['roleRef']['name'] == controller and binding['subjects'][0]['name'] == controller
    if not legacy:
        assert defaults['argo-workflows']['nameOverride'] == 'rock'
        alternate = render(chart, 'argo-workflows.enabled=true', 'rbac.create=false', name='rock-dev')
        assert ('Deployment', 'rock-dev-workflow-controller') in alternate
    assert pod['containers'][0]['image'].endswith(':v4.1.7')
    config = enabled['ConfigMap', controller + '-configmap']['data']['config']
    assert yaml.safe_load(config)['instanceID'] == 'rock-ci'
    for bad in ['argo-workflows.singleNamespace=false', 'argo-workflows.server.enabled=true',
                'argo-workflows.controller.instanceID.enabled=false', 'externalDatabase.engine=mariadb']:
        render(chart, 'argo-workflows.enabled=true', bad, reject=True)


def check_r5(chart, fresh, defaults):
    assert defaults['serviceAccount'] == {'create': True, 'name': ''}
    assert defaults['rbac'] == {'create': True, 'inventory': []}
    assert not {'headlamp', 'resourcePolicyConfigMap', 'serviceAccountName'} & defaults.keys()
    for retired in (ENABLE, 'headlamp.enabled=false', 'resourcePolicyConfigMap=rock-resources',
                    'resourcePolicyConfigMap=', 'serviceAccountName=existing', 'serviceAccountName='):
        error = render(chart, retired, reject=True)
        assert 'Retired values' in error and '--reset-values' in error, error
    assert defaults['logLevel'] == 'info'
    for job in ('rock-bootstrap', 'rock-migrate'):
        pod = fresh['Job', job]['template']['spec']
        assert pod['automountServiceAccountToken'] is False and 'volumes' not in pod
    for level in ('info', 'debug', 'warn', 'error'):
        objects = fresh if level == 'info' else render(chart, f'logLevel={level}')
        server, = objects['Deployment', 'rock-server']['template']['spec']['containers']
        assert {'name': 'ROCK_CONTROL_PLANE_LOG_LEVEL', 'value': level} in server['env']
        for field in ('namespace', 'name', 'uid'):
            assert {'name': 'ROCK_POD_' + field.upper(), 'valueFrom': {'fieldRef': {'fieldPath': 'metadata.' + field}}} in server['env']

    keys = check_cluster_binding(fresh)
    no_rbac = render(chart, *external, 'rbac.create=false')
    assert no_rbac == {k: v for k, v in fresh.items() if k not in keys}
    check_cluster_binding(render(chart, *external, 'serviceAccount.name=dedicated'), account='dedicated')
    existing = 'serviceAccount.create=false,serviceAccount.name=existing'
    check_cluster_binding(render(chart, *external, existing), account='existing', external_sa=True)
    unbound = render(chart, *external, existing, 'rbac.create=false')
    assert not any(kind in ('ServiceAccount', 'Role', 'RoleBinding', 'ClusterRole', 'ClusterRoleBinding')
                   for kind, _ in unbound)
    assert unbound['Deployment', 'rock-server']['template']['spec']['serviceAccountName'] == 'existing'
    check_cluster_binding(render(chart, 'compatibility.legacyApi=true,service.port=8090'), server='rock-api')
    check_cluster_binding(render(chart, name='42'), release='42', server='rock-42-server')
    # Both release and namespace differences must survive identical truncated prefixes.
    for ns, release in [('a' * 50, 'rock'), ('a' * 50, 'other'), ('a' * 49 + 'b', 'rock')]:
        check_cluster_binding(render(chart, *external, name=release, namespace=ns), release, ns, release + '-server')
    group = 'rbac.inventory[0].group=example.org,rbac.inventory[0].resources[0]='
    check_cluster_binding(render(chart, group + 'widgets'), inventory=[('example.org', 'widgets', 'list')])
    for bad in ('logLevel=trace', 'serviceAccount.create=false', 'serviceAccount.create=yes',
                'serviceAccount.name=bad/name', 'rbac.create=yes', 'rbac.create=null', 'rbac.clusterAdmin=true',
                group + '*', group + 'widgets/status', group + 'widgets,rbac.inventory[0].verbs[0]=get',
                'rbac.inventory[0].group=*,rbac.inventory[0].resources[0]=widgets'):
        render(chart, bad, reject=True)
    return keys


def workload(objects, name, port, secret, image):
    deployment = objects['Deployment', name]
    service = objects['Service', name]
    assert deployment['strategy']['type'] == 'Recreate' and deployment['replicas'] == 1
    assert service['selector'] == deployment['selector']['matchLabels']
    assert service['ports'] == [{'name': 'http', 'port': port, 'targetPort': 'http'}]
    pod = deployment['template']['spec']
    assert next(v for v in pod['volumes'] if v['name'] == 'config')['secret']['secretName'] == secret
    for (kind, _), spec in objects.items():
        if kind == 'Job' or spec is deployment:
            containers = spec['template']['spec']['containers']
            assert len(containers) == 1 and containers[0]['image'] == image
    return service['selector']


def check_headlamp(chart, release, server, lamp, *options, image=HEADLAMP_IMAGE):
    base = render(chart, *options, name=release)
    enabled = render(chart, *options, ENABLE, name=release)
    disabled = render(chart, *options, ENABLE, 'headlamp.enabled=false', name=release)
    if builtin:
        for objects, flag in [(base, 'true'), (enabled, 'true'), (disabled, 'false')]:
            template = objects['Deployment', server]['template']
            container, = template['spec']['containers']
            if not chart.endswith('.tgz') or candidate != '0.3.2-rc.3':
                assert template['metadata']['annotations']['kubectl.kubernetes.io/default-container'] == container['name']
            container['env'].remove({'name': 'ROCK_HEADLAMP_ENABLED', 'value': flag})
    assert 'headlamp' not in str(base).lower()
    assert disabled == base

    # Removing the three resources and server-only wiring must restore the original specs.
    deployment = enabled.pop(('Deployment', lamp))
    service = enabled.pop(('Service', lamp))
    policy = enabled.pop(('NetworkPolicy', lamp))
    labels = deployment['selector']['matchLabels']
    assert labels == {'app.kubernetes.io/name': 'rock', 'app.kubernetes.io/instance': release,
                      'app.kubernetes.io/component': 'headlamp'}
    assert labels.items() <= deployment['template']['metadata']['labels'].items()
    assert service == {'type': 'ClusterIP', 'selector': labels,
                       'ports': [{'name': 'http', 'port': 4466, 'targetPort': 'http'}]}
    proxy = base['Service', server]['selector']
    assert policy == {
        'podSelector': {'matchLabels': labels}, 'policyTypes': ['Ingress'],
        'ingress': [{'from': [{'podSelector': {'matchLabels': proxy}}],
                     'ports': [{'protocol': 'TCP', 'port': 4466}]}]
    }
    pod = deployment['template']['spec']
    assert pod['serviceAccountName'] == 'default' and pod['automountServiceAccountToken'] is True
    assert 'trial-credential' not in str(pod)
    assert not pod.get('hostNetwork') and not pod.get('initContainers')
    container, = pod['containers']
    assert container['image'] == image and 'command' not in container
    assert container['args'] == ['-in-cluster', '-in-cluster-context-name', 'rock',
                                 '-base-url', '/headlamp', '-proxy-auth']
    assert container['ports'] == [{'name': 'http', 'containerPort': 4466}]

    pod = enabled['Deployment', server]['template']['spec']
    container, = pod['containers']
    container['env'].remove({'name': 'ROCK_HEADLAMP_URL', 'value': f'http://{lamp}:4466'})
    container['env'].remove({'name': 'ROCK_HEADLAMP_TOKEN_FILE', 'value': '/headlamp/token'})
    container['volumeMounts'].remove({'name': 'headlamp', 'mountPath': '/headlamp', 'readOnly': True})
    pod['volumes'].remove({'name': 'headlamp', 'secret': {
        'secretName': 'trial-credential', 'optional': True, 'defaultMode': 0o440,
        'items': [{'key': 'token', 'path': 'token'}]}})
    assert enabled == base


def check_resource_policy(chart, defaults):
    # The published RC4 package predates the option but shares the development version.
    if chart.endswith('.tgz') and candidate in ('0.3.2-rc.3', '0.3.2-rc.4') and 'resourcePolicyConfigMap' not in defaults:
        return
    assert defaults['resourcePolicyConfigMap'] == ''
    policy = 'resourcePolicyConfigMap=rock-resources'
    for options in [[], ['mariadb.enabled=false', ENABLE, 'headlamp.enabled=false']]:
        base = render(chart, *options)
        assert 'ROCK_RESOURCE_POLICY_FILE' not in str(base) and 'resource-policy' not in str(base)
        native = render(chart, *options, policy)
        pod = native['Deployment', 'rock-server']['template']['spec']
        server, = pod['containers']
        server['env'].remove({'name': 'ROCK_RESOURCE_POLICY_FILE', 'value': '/resource-policy/namespaces.json'})
        server['volumeMounts'].remove({'name': 'resource-policy', 'mountPath': '/resource-policy', 'readOnly': True})
        pod['volumes'].remove({'name': 'resource-policy', 'configMap': {
            'name': 'rock-resources', 'items': [{'key': 'namespaces.json', 'path': 'namespaces.json'}]}})
        # No new RBAC, Headlamp resources, init container or hook changes.
        assert native == base
    render(chart, policy, 'headlamp.enabled=true,headlamp.existingSecret=trial-credential', reject=True)
    if candidate == '0.4.0-rc.1':
        render(chart, policy, ENABLE, reject=True)
    else:
        assert defaults['logLevel'] == 'info'
        for level in ('info', 'debug', 'warn', 'error'):
            both = render(chart, policy, ENABLE, *([] if level == 'info' else [f'logLevel={level}']))
            pod = both['Deployment', 'rock-server']['template']['spec']
            assert pod['serviceAccountName'] == 'rock-server'
            env = {v['name']: v.get('value') for v in pod['containers'][0]['env']}
            assert env['ROCK_RESOURCE_POLICY_FILE'] == '/resource-policy/namespaces.json'
            assert env['ROCK_HEADLAMP_TOKEN_FILE'] == '/headlamp/token'
            assert env['ROCK_CONTROL_PLANE_LOG_LEVEL'] == level
        render(chart, 'logLevel=trace', reject=True)
    for bad in ('true', 'bad/name', 'a' * 254):
        render(chart, f'resourcePolicyConfigMap={bad}', reject=True)


chart = sys.argv[1]
meta = metadata(chart)
candidate = meta['version']
r5 = r5_schema(candidate) is not None
builtin = candidate not in ('0.2.0', '0.3.0', '0.3.1', '0.3.2-rc.1', '0.3.2-rc.2')
defaults = yaml.safe_load(subprocess.check_output([HELM, 'show', 'values', chart], text=True))
managed_rbac = not chart.endswith('.tgz') or 'rbac' in defaults
# Keep the documented v0.2.0 packaged release drill reproducible.
if not r5:
    assert re.fullmatch(r'0\.[34]\.\d+(-rc\.[1-9]\d*)?', candidate) or (candidate == '0.2.0' and chart.endswith('.tgz'))
if candidate.startswith('0.4.'):
    released = chart.endswith('.tgz') and candidate in ('0.4.0-rc.1', '0.4.0-rc.2', '0.4.0-rc.3')
    schema = '53' if released else ('56' if managed_rbac else '55')
    if managed_rbac and not re.fullmatch(r'0\.4\.0-rc\.[1-8]', candidate):
        schema = '58'
    assert meta['annotations']['rock.dev/database-schema'] == schema
repository = 'rock-server' if candidate in ('0.2.0', '0.3.0') else 'ghcr.io/astro24002/rock-server'
server_image = repository + ':' + candidate
external = [] if candidate in ('0.2.0', '0.3.0') else ['mariadb.enabled=false']
pg_only = 'postgresql' in defaults and 'mariadb' not in defaults
if pg_only:
    external = ['postgresql.enabled=false,minio.enabled=false']
    check_rc2(chart)
fresh = render(chart, *external)
if r5_schema(candidate) in (71, 72, 73):
    check_source_snapshots(chart, fresh)
if 'objectStorage' in defaults:
    check_object_storage(chart)
if 'postgresql' in defaults:
    check_postgresql(chart)
optional_origin = r5 or not chart.endswith('.tgz') or (candidate.startswith('0.4.') and candidate not in ('0.4.0-rc.1', '0.4.0-rc.2'))
if optional_origin:
    for objects in (fresh, render(chart, 'publicOrigin='), render(chart, 'publicOrigin=null'),
                    render(chart, 'ingress.enabled=true,ingress.host=rock.example.com,ingress.tlsSecretName=cert')):
        server, = objects['Deployment', 'rock-server']['template']['spec']['containers']
        assert {'name': 'ROCK_CONTROL_PLANE_PUBLIC_ORIGIN', 'value': ''} in server['env']
    render(chart, 'publicOrigin=/', reject=True)
expected = {('Deployment', 'rock-server'), ('Service', 'rock-server'),
            ('Job', 'rock-migrate'), ('Job', 'rock-bootstrap')}
if builtin:
    if r5:
        expected.update(check_r5(chart, fresh, defaults))
    else:
        check_resource_policy(chart, defaults)
    render(chart, 'bootstrap.existingSecret=rock-bootstrap', reject=True)
    expected.add(('ServiceAccount', 'rock-server'))
    job = fresh['Job', 'rock-bootstrap']['template']['spec']
    assert job['containers'][0]['args'] == ['-default-admin'] and 'volumes' not in job
    account = 'serviceAccount.create=false,serviceAccount.name=existing,rbac.create=false' if r5 else 'serviceAccountName=existing'
    custom = render(chart, account, 'bootstrap.enabled=false')
    assert ('ServiceAccount', 'rock-server') not in custom
    assert ('ServiceAccount', 'existing') not in custom
    assert not any(kind.endswith(('Role', 'RoleBinding')) for kind, _ in custom)
    if managed_rbac and not r5:
        binding = check_server_binding(fresh)
        expected.add(binding)
        assert render(chart, *external, 'rbac.create=false') == {k: v for k, v in fresh.items() if k != binding}
        check_server_binding(render(chart, 'compatibility.legacyApi=true,service.port=8090'), server='rock-api')
        check_server_binding(render(chart, name='42'), 'rock-42-server')
        for bad in ('rbac.create=yes', 'rbac.create=null', 'rbac.clusterAdmin=true'):
            render(chart, bad, reject=True)
    custom_pod = custom['Deployment', 'rock-server']['template']['spec']
    assert custom_pod['serviceAccountName'] == 'existing'
    if not chart.endswith('.tgz') or candidate != '0.3.2-rc.3':
        assert custom_pod['serviceAccount'] == custom_pod['serviceAccountName']
    assert [c['name'] for c in custom['Deployment', 'rock-server']['template']['spec']['initContainers']] == ['wait-database', 'migrate']
assert set(fresh) == expected
workload(fresh, 'rock-server', 80, 'rock-secret', server_image)
if external:
    assert 'initContainers' not in fresh['Deployment', 'rock-server']['template']['spec']
    assert 'migration-url' in str(fresh['Job', 'rock-migrate'])
    assert 'database-dsn' in str(fresh['Job', 'rock-bootstrap'])
if external and not pg_only:
    for options, host, port, user, database, secret in [
        ([], 'rock-mariadb', 3306, 'rock', 'rock', 'rock-mariadb-auth'),
        (['mariadb.fullnameOverride=db,mariadb.primary.service.ports.mysql=3307',
          'mariadb.auth.database=platform,mariadb.auth.username=app,mariadb.auth.existingSecret=db-auth'],
         'db', 3307, 'app', 'platform', 'db-auth'),
    ]:
        objects = render(chart, *options)
        assert not any(kind in ('Job', 'Secret') for kind, _ in objects)
        db = objects['StatefulSet', host]
        assert db['volumeClaimTemplates'][0]['spec']['resources']['requests']['storage'] == '8Gi'
        assert '@sha256:' in db['template']['spec']['containers'][0]['image']
        ingress = objects['NetworkPolicy', host]['ingress']
        assert all(rule.get('from') for rule in ingress)
        assert any({'podSelector': {'matchLabels': {'app.kubernetes.io/name': 'rock',
                                                    'app.kubernetes.io/instance': 'rock'}}} in rule['from']
                   for rule in ingress)
        assert objects['Service', host]['ports'][0]['port'] == port
        pod = objects['Deployment', 'rock-server']['template']['spec']
        assert [c['name'] for c in pod['initContainers']] == ['wait-database', 'migrate', 'bootstrap']
        if builtin:
            assert pod['initContainers'][-1]['args'] == ['-default-admin']
            assert not any(c.get('volumeMounts') for c in pod['initContainers'])
            assert pod['serviceAccountName'] == 'rock-server' and not pod['automountServiceAccountToken']
            if not chart.endswith('.tgz') or candidate != '0.3.2-rc.3':
                assert pod['serviceAccount'] == pod['serviceAccountName']
            assert {'name': 'kubernetes-api', 'readOnly': True,
                    'mountPath': '/var/run/secrets/kubernetes.io/serviceaccount'} in pod['containers'][0]['volumeMounts']
            sources = next(v['projected']['sources'] for v in pod['volumes'] if v['name'] == 'kubernetes-api')
            assert sources[0]['serviceAccountToken'] == {'path': 'token', 'expirationSeconds': 3600}
            assert sources[1]['configMap']['name'] == 'kube-root-ca.crt'
            assert sources[2]['downwardAPI']['items'][0]['fieldRef']['fieldPath'] == 'metadata.namespace'
            if r5:
                check_cluster_binding(objects)
            elif managed_rbac:
                check_server_binding(objects)
            else:
                assert not any(kind.endswith(('Role', 'RoleBinding')) for kind, _ in objects)
        assert 'mariadb-root-password' not in str(pod) and 'database-dsn' not in str(pod)
        for c in pod['initContainers'] + pod['containers']:
            assert c['image'] == server_image
            password, dsn = c['env'][:2]
            assert password['name'] == 'ROCK_DB_PASSWORD'
            assert password['valueFrom']['secretKeyRef'] == {'name': secret, 'key': 'mariadb-password'}
            base = f'{user}:$(ROCK_DB_PASSWORD)@tcp({host}:{port})/{database}'
            if c['name'] == 'migrate':
                assert dsn == {'name': 'MIGRATION_URL', 'value': f'mysql://{base}?multiStatements=true'}
            else:
                assert dsn == {'name': 'ROCK_CONTROL_PLANE_DATABASE_DSN', 'value': f'{base}?parseTime=true&loc=UTC'}
    for bad in ('mariadb.auth.existingSecret=', 'mariadb.auth.existingSecret=rock-secret',
                'mariadb.auth.username=root', 'mariadb.auth.password=secret',
                'mariadb.architecture=replication', 'mariadb.primary.persistence.enabled=false'):
        render(chart, bad, reject=True)
    if candidate != '0.3.1':
        restored = render(chart, 'bootstrap.enabled=false,databaseRestore=true',
                          'mariadb.metrics.enabled=true,mariadb.volumePermissions.enabled=true')
        assert restored['Deployment', 'rock-server']['replicas'] == 0
        assert not any(kind.endswith(('Role', 'RoleBinding')) for kind, _ in restored)
        db = restored['StatefulSet', 'rock-mariadb']
        assert db['volumeClaimTemplates'][0]['metadata']['annotations']['rock.dev/mariadb-version'] == '12.3.2'
        pod = db['template']['spec']
        images = {c['image'] for c in pod['initContainers'] + pod['containers']}
        assert images == {
            'registry-1.docker.io/bitnami/mariadb@sha256:a1b946eaefe2da489f518daf6b00493b873b4593f3fe650658725a0a799f5e7b',
            'registry-1.docker.io/bitnami/mysqld-exporter@sha256:c04cd11dc189b5e2e33f01fc39ac774b4dbbb4a5de8c943375ac15a503eb6c86',
            'registry-1.docker.io/bitnami/os-shell@sha256:d38549182ca4924d9c55bc430d3636e0680b6a327087004c73f73b23d80f0d77',
        }
        render(chart, 'databaseRestore=true', reject=True)
        render(chart, 'databaseRestore=true,bootstrap.enabled=false,mariadb.enabled=false', reject=True)
        render(chart, 'mariadb.image.digest=', reject=True)
if not chart.endswith('.tgz') or candidate not in ('0.2.0', '0.3.0', '0.3.1', '0.3.2-rc.1'):
    for origin in ('http://10.0.0.1:31887', 'http://172.16.0.1', 'http://172.31.255.254', 'http://192.168.1.1:65535'):
        lan = render(chart, f'publicOrigin={origin}/')
        server, = lan['Deployment', 'rock-server']['template']['spec']['containers']
        assert {'name': 'ROCK_CONTROL_PLANE_PUBLIC_ORIGIN', 'value': origin} in server['env']
        assert lan['Service', 'rock-server'].get('type', 'ClusterIP') == 'ClusterIP'
for invalid in ('rock.example.com', '203.0.113.2', '172.15.0.1', '172.32.0.1', '10.0.0.256', '10.0.0.1.example.com',
                '10.0.0.1:0', '10.0.0.1:65536', '10.0.0.1/login', '10.0.0.1?query', '10.0.0.1#fragment'):
    render(chart, f'publicOrigin=http://{invalid}', reject=True)
digest = 'sha256:' + 'a' * 64
tls_options = ('ingress.enabled=true,ingress.host=rock.example.com,ingress.tlsSecretName=cert',
               'publicOrigin=https://rock.example.com,service.port=8888',
               f'image.repository=localhost:15002/test,image.digest={digest}')
tls = render(chart, *tls_options, name='42')
workload(tls, 'rock-42-server', 8888, 'rock-secret', 'localhost:15002/test@' + digest)
ingress = tls['Ingress', 'rock-42-server']
assert ingress['tls'][0]['secretName'] == 'cert'
assert ingress['rules'][0]['http']['paths'][0]['backend']['service'] == {
    'name': 'rock-42-server', 'port': {'number': 8888}}
legacy = 'compatibility.legacyApi=true,service.port=8090'
if not r5 and candidate != '0.2.0':
    check_headlamp(chart, 'rock', 'rock-server', 'rock-headlamp')
    check_headlamp(chart, 'rock', 'rock-api', 'rock-headlamp', legacy, 'serviceAccountName=custom')
    check_headlamp(chart, '42', 'rock-42-server', 'rock-42-headlamp', *tls_options,
                   f'headlamp.image.repository=localhost:15002/mirror,headlamp.image.digest={digest}',
                   image='localhost:15002/mirror@' + digest)
    for bad in ('headlamp.enabled=true,headlamp.existingSecret=trial-credential',
                'headlamp.enabled=true,headlamp.trustedUsersOnly=true',
                ENABLE + ',headlamp.trustedUsersOnly=yes', ENABLE + ',headlamp.existingSecret=bad/name',
                ENABLE + ',headlamp.token=forbidden', ENABLE + ',headlamp.image.tag=latest',
                ENABLE + ',headlamp.image.repository=test:latest', ENABLE + ',headlamp.image.digest=',
                ENABLE + ',headlamp.image.digest=sha256:bad'):
        render(chart, bad, reject=True)
for bad in ('nginx.enabled=false', 'service.port=0', 'service.port=65536',
            'compatibility.legacyApi=true', 'ingress.enabled=true',
            'ingress.enabled=true,ingress.host=other.example.com,ingress.tlsSecretName=cert,publicOrigin=https://rock.example.com',
            'ingress.enabled=true,ingress.host=rock.example.com,publicOrigin=https://rock.example.com',
            'image.digest=bad', 'image.tag=test,image.digest=' + digest):
    render(chart, bad, reject=True)
for baseline in sys.argv[2:]:
    previous = metadata(baseline)['version']
    if r5 and (previous in ('0.4.0', '0.4.1') or r5_schema(previous) is not None):
        legacy_proxy = previous.startswith('0.4.')
        if not legacy_proxy:
            assert r5_schema(previous) <= r5_schema(candidate), 'Refusing R5 schema downgrade'
        for options in ([], external):
            old_db = any(d['name'] == 'mariadb' for d in metadata(baseline).get('dependencies', []))
            old_options = ['mariadb.enabled=false'] if options and old_db else options
            before = render(baseline, *old_options, ENABLE if legacy_proxy else 'bootstrap.enabled=false')
            after = render(chart, *options, 'bootstrap.enabled=false')
            bindings = check_cluster_binding(after)
            if legacy_proxy:
                # Model reset-values: the old release used the proxy, the candidate must not.
                assert ('Deployment', 'rock-headlamp') in before and ('Secret', 'trial-credential') not in before
                assert ('Secret', 'trial-credential') not in after
                check_server_binding(before)
            else:
                assert check_cluster_binding(before) == bindings
            assert workload(before, 'rock-server', 80, 'rock-secret', repository + ':' + previous) == workload(
                after, 'rock-server', 80, 'rock-secret', server_image)
            if not options:
                if pg_only and old_db:
                    assert ('StatefulSet', 'rock-mariadb') not in after
                    assert ('StatefulSet', 'rock-postgresql') not in before
                else:
                    db = ('StatefulSet', 'rock-postgresql' if pg_only else 'rock-mariadb')
                    assert before[db]['volumeClaimTemplates'] == after[db]['volumeClaimTemplates']
        continue
    if previous in ('0.2.0', '0.3.0'):
        assert candidate not in ('0.2.0', previous)
        for name, port, options in [('rock-server', 80, []), ('rock-api', 8090, [legacy])]:
            before = render(baseline, *options, 'existingSecret=custom-config')
            after = render(chart, *external, *options, 'existingSecret=custom-config', *([] if r5 else [ENABLE]))
            assert workload(before, name, port, 'custom-config', 'rock-server:' + previous) == workload(
                after, name, port, 'custom-config', server_image)
        continue
    assert previous == '0.1.0', previous
    for secret in ('rock-config', 'custom-config'):
        before = render(baseline, *([] if secret == 'rock-config' else [f'existingSecret={secret}']))
        after = render(chart, *external, legacy, f'existingSecret={secret}')
        assert ('Service', 'rock-nginx') in before and ('Service', 'rock-nginx') not in after
        assert workload(before, 'rock-api', 8090, secret, 'rock-controlplane:0.1.0') == workload(
            after, 'rock-api', 8090, secret, server_image)
print('Chart contracts OK')
