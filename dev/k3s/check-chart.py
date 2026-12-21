"""Render candidate and optional v0.1.0 package without cluster access."""
import os
import subprocess
import sys

import yaml


def render(chart, *values, name='rock', reject=False):
    cmd = [os.getenv('HELM', 'helm'), 'template', name, chart, '--set', 'bootstrap.enabled=true']
    for value in values:
        cmd.extend(['--set', value])
    result = subprocess.run(cmd, text=True, capture_output=True)
    if reject:
        assert result.returncode != 0, values
        return
    assert not result.returncode, result.stderr
    return {(doc['kind'], doc['metadata']['name']): doc.get('spec', {})
            for doc in yaml.safe_load_all(result.stdout) if doc}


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


chart = sys.argv[1]
fresh = render(chart)
assert set(fresh) == {('Deployment', 'rock-server'), ('Service', 'rock-server'),
                      ('Job', 'rock-migrate'), ('Job', 'rock-bootstrap')}
workload(fresh, 'rock-server', 80, 'rock-secret', 'rock-server:0.2.0')
digest = 'sha256:' + 'a' * 64
tls = render(chart, 'ingress.enabled=true,ingress.host=rock.example.com,ingress.tlsSecretName=cert',
             'publicOrigin=https://rock.example.com,service.port=8888',
             f'image.repository=localhost:15002/test,image.digest={digest}', name='42')
workload(tls, 'rock-42-server', 8888, 'rock-secret', 'localhost:15002/test@' + digest)
ingress = tls['Ingress', 'rock-42-server']
assert ingress['tls'][0]['secretName'] == 'cert'
assert ingress['rules'][0]['http']['paths'][0]['backend']['service'] == {
    'name': 'rock-42-server', 'port': {'number': 8888}}
for bad in ('nginx.enabled=false', 'service.port=0', 'service.port=65536',
            'compatibility.legacyApi=true', 'ingress.enabled=true',
            'ingress.enabled=true,ingress.host=other.example.com,ingress.tlsSecretName=cert',
            'ingress.enabled=true,ingress.host=rock.example.com,publicOrigin=https://rock.example.com',
            'image.digest=bad', 'image.tag=test,image.digest=' + digest):
    render(chart, bad, reject=True)
if len(sys.argv) > 2:
    for secret in ('rock-config', 'custom-config'):
        before = render(sys.argv[2], *([] if secret == 'rock-config' else [f'existingSecret={secret}']))
        after = render(chart, 'compatibility.legacyApi=true,service.port=8090', f'existingSecret={secret}')
        assert ('Service', 'rock-nginx') in before and ('Service', 'rock-nginx') not in after
        assert workload(before, 'rock-api', 8090, secret, 'rock-controlplane:0.1.0') == workload(
            after, 'rock-api', 8090, secret, 'rock-server:0.2.0')
print('Chart contracts OK')
