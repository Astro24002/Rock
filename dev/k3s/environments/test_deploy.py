"""Offline checks for the local Helm runner's R5 schemas and smoke probes."""
import json
import os
import unittest
from unittest.mock import patch
from urllib.error import HTTPError

from dev.k3s.environments import deploy


@patch.dict(os.environ, {}, clear=True)
class ChartSettingsTest(unittest.TestCase):
    def settings(self, previous, installed, candidate, schema, **overrides):
        row = {'revision': 1, 'status': 'deployed', 'app_version': previous}
        metadata = (f'annotations:\n  rock.dev/database-schema: "{schema}"\n'
                    f'appVersion: {candidate}\nversion: {candidate}')
        values = json.dumps({'localAcceptanceSchema': installed, **overrides})
        with patch.object(deploy, 'output', side_effect=[metadata, values]):
            return deploy.chart_settings('rock-test', row, 'rock.tgz')

    def test_r5_upgrades(self):
        for previous, installed, candidate, schema in (
            ('0.5.0-rc.2', 64, '0.5.0-dev.3', 65),
            ('0.5.0-rc.2', 64, '0.5.0-dev.4', 66),
            ('0.5.0-dev.3', 65, '0.5.0-dev.4', 66),
            ('0.5.0-dev.4', 66, '0.5.0-dev.4', 66),
            ('0.5.0-rc.2', 64, '0.5.0-dev.5', 67),
            ('0.5.0-dev.3', 65, '0.5.0-dev.5', 67),
            ('0.5.0-dev.4', 66, '0.5.0-dev.5', 67),
            ('0.5.0-dev.5', 67, '0.5.0-dev.5', 67),
            ('0.5.0-dev.1', 64, '0.5.0-dev.6', 68),
            ('0.5.0-dev.2', 64, '0.5.0-dev.6', 68),
            ('0.5.0-rc.1', 64, '0.5.0-dev.6', 68),
            ('0.5.0-rc.2', 64, '0.5.0-dev.6', 68),
            ('0.5.0-dev.3', 65, '0.5.0-dev.6', 68),
            ('0.5.0-dev.4', 66, '0.5.0-dev.6', 68),
            ('0.5.0-dev.5', 67, '0.5.0-dev.6', 68),
            ('0.5.0-dev.6', 68, '0.5.0-dev.6', 68),
            ('0.5.0-dev.6', 68, '0.5.0-dev.7', 69),
            ('0.5.0-dev.7', 69, '0.5.0-dev.7', 69),
            ('0.5.0-rc.2', 64, '0.5.0-rc.3', 69),
            ('0.5.0-dev.7', 69, '0.5.0-rc.3', 69),
            ('0.5.0-rc.3', 69, '0.5.0-rc.4', 69),
            ('0.5.0-dev.7', 69, '0.6.0-dev.1', 69),
            ('0.5.0-rc.4', 69, '0.5.0', 69),
            ('0.5.0', 69, '0.6.0-dev.1', 69),
            ('0.6.0-dev.1', 69, '0.6.0-dev.1', 69),
            ('0.6.0-dev.1', 69, '0.6.0-dev.2', 71),
            ('0.6.0-dev.2', 71, '0.6.0-dev.2', 71),
            ('0.6.0-dev.2', 71, '0.6.0-dev.3', 72),
            ('0.6.0-dev.3', 72, '0.6.0-dev.3', 72),
            ('0.5.0-rc.4', 69, '0.6.0-rc.1', 72),
            ('0.5.0', 69, '0.6.0-rc.1', 72),
            ('0.6.0-dev.3', 72, '0.6.0-rc.1', 72),
        ):
            with self.subTest(previous=previous, candidate=candidate):
                self.assertEqual(self.settings(previous, installed, candidate, schema),
                                 ['--set', f'localAcceptanceSchema={schema}'])

    def test_reject_downgrade_and_mismatched_schemas(self):
        with self.assertRaisesRegex(RuntimeError, 'PostgreSQL installation'):
            self.settings('0.6.0-rc.1', 72, '0.6.0-rc.2', 72)
        with self.assertRaisesRegex(RuntimeError, 'PostgreSQL installation'):
            self.settings('0.6.0-rc.2', 72, '0.6.0-rc.3', 73)
        with self.assertRaisesRegex(RuntimeError, 'downgrade'):
            self.settings('0.6.0-dev.2', 71, '0.6.0-dev.1', 69)
        with self.assertRaisesRegex(RuntimeError, 'schema marker'):
            self.settings('0.6.0-dev.1', 71, '0.6.0-dev.2', 71)
        for candidate, schema in [('0.6.0-dev.1', 71), ('0.6.0-dev.2', 69), ('0.6.0-dev.2', 70)]:
            with self.assertRaisesRegex(RuntimeError, 'Chart/schema'):
                self.settings('0.6.0-dev.1', 69, candidate, schema)
        with self.assertRaisesRegex(RuntimeError, 'sourceSnapshots'):
            self.settings('0.6.0-dev.2', 71, '0.6.0-dev.2', 71, sourceSnapshots={'enabled': True})
        with self.assertRaisesRegex(RuntimeError, 'downgrade'):
            self.settings('0.5.0-rc.3', 69, '0.5.0-rc.2', 64)
        with self.assertRaisesRegex(RuntimeError, 'Chart/schema'):
            self.settings('0.5.0-rc.2', 64, '0.5.0-rc.3', 65)
        with self.assertRaisesRegex(RuntimeError, 'downgrade'):
            self.settings('0.5.0-dev.4', 66, '0.5.0-dev.3', 65)
        with self.assertRaisesRegex(RuntimeError, 'schema marker'):
            self.settings('0.5.0-dev.3', 66, '0.5.0-dev.4', 66)
        with self.assertRaisesRegex(RuntimeError, 'Chart/schema'):
            self.settings('0.5.0-dev.3', 65, '0.5.0-dev.4', 65)
        with self.assertRaisesRegex(RuntimeError, 'downgrade'):
            self.settings('0.5.0-dev.5', 67, '0.5.0-dev.4', 66)
        with self.assertRaisesRegex(RuntimeError, 'schema marker'):
            self.settings('0.5.0-dev.4', 67, '0.5.0-dev.5', 67)
        with self.assertRaisesRegex(RuntimeError, 'Chart/schema'):
            self.settings('0.5.0-dev.4', 66, '0.5.0-dev.5', 66)
        with self.assertRaisesRegex(RuntimeError, 'downgrade'):
            self.settings('0.5.0-dev.6', 68, '0.5.0-dev.5', 67)
        with self.assertRaisesRegex(RuntimeError, 'schema marker'):
            self.settings('0.5.0-dev.5', 68, '0.5.0-dev.6', 68)
        with self.assertRaisesRegex(RuntimeError, 'Chart/schema'):
            self.settings('0.5.0-dev.5', 67, '0.5.0-dev.6', 67)


class SmokeTest(unittest.TestCase):
    def test_oci_routes_by_version(self):
        base = 'http://rock.test'

        def get(url, timeout):
            path = url.removeprefix(base)
            paths.add(path)
            if path.startswith('/v1/'):
                raise HTTPError(url, 401, 'Unauthorized', {}, None)
            if path == '/admin/artifacts':
                return b'<html><div id="platform-artifacts"></div></html>'
            if path.startswith('/admin/settings'):
                return f'<html><div data-page="{path}"></div></html>'.encode()
            return b'<html><div id="platform-namespaces"></div><script src="/app.js"></script></html>'

        probes = {}
        for version, inventory in [('0.5.0-dev.4', True), ('0.5.0-dev.5', False), ('0.5.0-dev.6', False),
                                   ('0.5.0-rc.3', False), ('0.5.0-rc.4', False), ('0.5.0', False),
                                   ('0.6.0-dev.1', False), ('0.6.0-dev.2', False), ('0.6.0-dev.3', False),
                                   ('0.6.0-rc.1', False), ('0.6.0-rc.2', False), ('0.6.0-rc.3', False)]:
            paths = set()
            probes[version] = paths
            with self.subTest(version=version), patch.object(deploy, 'get', get), \
                    patch('urllib.request.urlopen') as urlopen:
                asset = urlopen.return_value.__enter__.return_value
                asset.headers.get_content_type.return_value = 'application/javascript'
                asset.read.return_value = b'x'
                deploy.smoke('rock-dev', version, base)
                self.assertIn('/admin/registries', paths)
                self.assertIn('/v1/admin/platform-registries', paths)
                self.assertEqual('/admin/artifacts' in paths, inventory)
        self.assertEqual(probes['0.5.0-dev.6'], probes['0.5.0-dev.5'])
        self.assertEqual(probes['0.6.0-dev.1'], probes['0.5.0-rc.4'])
        self.assertEqual(probes['0.6.0-dev.2'], probes['0.6.0-dev.1'])
        self.assertEqual(probes['0.6.0-dev.3'], probes['0.6.0-dev.2'])
        self.assertEqual(probes['0.6.0-rc.1'], probes['0.6.0-dev.3'])
        self.assertEqual(probes['0.6.0-rc.2'], probes['0.6.0-rc.1'])
        self.assertEqual(probes['0.6.0-rc.3'], probes['0.6.0-rc.2'])
        self.assertEqual(probes['0.5.0'], probes['0.5.0-rc.4'])
        self.assertEqual(probes['0.5.0-rc.4'] - probes['0.5.0-rc.3'], {
            '/admin/settings', '/admin/settings/security', '/admin/settings/retention',
            '/admin/settings/integrations', '/v1/admin/settings/security'})
