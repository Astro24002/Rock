"""Validate the local delivery backlog and print the next safe work item."""

import json
import re
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parent


def check(condition, message):
    if not condition:
        raise ValueError(message)


def document(name):
    path = (ROOT / name).resolve()
    check(ROOT in path.parents and path.suffix == '.md' and path.is_file(), f'无效文档: {name}')
    text = path.read_text(encoding='utf-8')
    check(text.strip(), f'空文档: {name}')
    return text


def validate(plan):
    check(plan['schema'] == 1, '未知任务格式')
    focus = plan.get('focus_phases', list(plan['phases']))
    check(isinstance(focus, list) and focus and len(set(focus)) == len(focus)
          and set(focus) <= set(plan['phases']), '无效的当前实施阶段')
    requirements = re.findall(r'^\| (REQ-\d+) \|', document('product.md'), re.M)
    check(requirements and len(set(requirements)) == len(requirements), '需求缺失或重复')
    covered, phases, seen = set(), set(), {}
    for phase in plan['phases'].values():
        document(phase['design'])
    for task in plan['tasks']:
        key, priority, state = task['id'], task['priority'], task['status']
        phase = key.partition('-')[0]
        check(re.fullmatch(r'[DER][1-9]\d*-\d{2}', key) and key not in seen, f'任务编号错误或重复: {key}')
        check(phase in plan['phases'] and priority in ('P0', 'P1', 'P2', 'P3'), f'{key}: 阶段或优先级错误')
        check(state in ('todo', 'doing', 'blocked', 'done'), f'{key}: 状态错误')
        check(task['title'].strip() and task['accept'].strip(), f'{key}: 标题或验收条件缺失')
        for field in ('req', 'needs', 'dev_needs'):
            items = task.get(field, []) if field == 'dev_needs' else task[field]
            check(isinstance(items, list) and len(set(items)) == len(items), f'{key}: {field} 格式错误或重复')
        check(task['req'] and set(task['req']) <= set(requirements), f'{key}: 未关联有效需求')
        # Requiring topological order also rules out self references and cycles.
        for dep in task['needs']:
            check(dep in seen and seen[dep]['priority'] <= priority, f'{key}: 无效、后置或倒挂依赖 {dep}')
            if state in ('doing', 'done'):
                check(seen[dep]['status'] == 'done', f'{key}: 依赖 {dep} 未验收')
        local = task.get('local', 'todo')
        check(local in ('todo', 'doing', 'tested'), f'{key}: 本地进度错误')
        for dep in task.get('dev_needs', task['needs']):
            check(dep in seen and seen[dep]['priority'] <= priority, f'{key}: 本地开发依赖错误 {dep}')
            if local != 'todo':
                check(locally_ready(seen[dep]), f'{key}: 本地开发依赖未满足 {dep}')
        if local == 'tested':
            check(key in document(task['local_evidence']), f'{key}: 缺少本地测试记录')
        if state == 'doing' or local == 'doing':
            check(task['owner'].strip(), f'{key}: 缺少负责人')
        if state == 'blocked':
            check(task['reason'].strip() and task['unblock'].strip(), f'{key}: 缺少阻塞描述')
        if state == 'done':
            check(task['evidence'] == f'evidence/{key}.md', f'{key}: 验收记录路径错误')
            check(key in document(task['evidence']), f'{key}: 验收记录缺少任务编号')
        phases.add(phase)
        covered.update(task['req'])
        seen[key] = task
    check(phases == set(plan['phases']), '存在空阶段')
    check(covered == set(requirements), f'未覆盖需求: {sorted(set(requirements) - covered)}')
    return seen


def locally_ready(task):
    return task['status'] == 'done' or task.get('local') == 'tested'


def development_queue(tasks):
    return [t for t in tasks.values() if t['status'] not in ('done', 'blocked')
            and not locally_ready(t)
            and all(locally_ready(tasks[d]) for d in t.get('dev_needs', t['needs']))]


def report(plan):
    tasks = validate(plan)
    print(f'{len(tasks)} 项任务 | {len(plan["phases"])} 个阶段 |', dict(Counter(t['status'] for t in tasks.values())))
    focus = set(plan.get('focus_phases', plan['phases']))
    pending = [t for t in tasks.values() if t['status'] != 'done' and t['id'].partition('-')[0] in focus]
    deferred = [p for p in plan['phases'] if p not in focus]
    if deferred:
        print('当前实施范围:', ', '.join(p for p in plan['phases'] if p in focus), '| 暂缓:', ', '.join(deferred))
    if not pending:
        print('当前范围任务均已记录验收，请复核放行证据。')
        return
    pending.sort(key=lambda t: t['priority'])
    for t in pending:
        if t['status'] == 'blocked':
            print(f"阻塞 {t['id']}: {t['reason']}；解除条件: {t['unblock']}")
    active = [t for t in pending if t['status'] == 'doing']
    ready = [t for t in pending if t['status'] == 'todo' and all(tasks[d]['status'] == 'done' for d in t['needs'])]
    tested = [t['id'] for t in pending if t.get('local') == 'tested']
    if tested:
        print('本地测试通过，未正式验收:', ', '.join(tested))
    queue = sorted((t for t in development_queue(tasks) if t['id'].partition('-')[0] in focus), key=lambda t: t['priority'])
    for t in queue:
        print('本地进行中' if t.get('local') == 'doing' else '可并行开发', t['priority'], t['id'], t['title'])
    if not active and not ready and not queue:
        print('无独立开发任务，先处理阻塞。')
    for t in active or ready[:1]:
        phase = plan['phases'][t['id'].partition('-')[0]]
        print(t['priority'], t['id'], t['title'], t.get('owner', '') if t['status'] == 'doing' else '待领取')
        print('需求:', ', '.join(t['req']), '| 设计:', phase['design'])
        print('依赖证据:', ', '.join(tasks[d]['evidence'] for d in t['needs']) or '无')
        print('验收:', t['accept'])


if __name__ == '__main__':
    try:
        report(json.loads((ROOT / 'backlog.json').read_text(encoding='utf-8')))
    except (OSError, KeyError, ValueError, TypeError, AttributeError) as exc:
        raise SystemExit(f'计划校验失败: {exc}')
