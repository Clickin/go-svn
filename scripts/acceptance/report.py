import difflib
import re
import shlex


def results(log, suite):
    rows = {}
    block = []
    for line in log.read_text(errors='replace').splitlines():
        match = re.fullmatch(r'(PASS|FAIL|XFAIL|XPASS|SKIP): +(\w+)_tests\.py (\d+): (.*)', line)
        if not match:
            block.append(line)
            continue
        status, name, num, title = match.groups()
        if name != suite or int(num) != len(rows) + 1:
            raise ValueError(f'Unexpected test ID in {log}: {line}')
        rows[int(num)] = status, title, '\n'.join(block) if status != 'PASS' else ''
        block.clear()
    if not rows:
        raise ValueError(f'No results in {log}')
    return rows


def diagnose(block):
    cmd = block.rsplit('I: CMD: ', 1)[-1]
    missing = re.search(r"Unknown editor command '([^']+)'", cmd)
    error = re.search(r'^I: (\w+: E\d+: .+)$', cmd, re.M) or re.search(r'^[WE]: (.+)$', block, re.M)
    client = ' '.join(cmd.removeprefix('/bin-svn/').removeprefix('/tmp/bin-go/').split()[:2])
    if client == 'svn -m':
        try:
            client = 'svn ' + shlex.split(cmd.splitlines()[0])[3]
        except (ValueError, IndexError):
            client = 'svn'  # A multi-line log message can split the command.
    elif client.startswith('svnmucc '):
        client = 'svnmucc'
    if missing:
        category, wire = 'not implemented', missing[1]
    elif client in ('svn ls', 'svn up'):
        category, wire = 'probable defect', {'svn ls': 'list', 'svn up': 'update'}[client]
    else:
        category, wire = 'needs triage', '?'
    return category, wire, client, error[1] if error else 'see log'


def report(out, suites, data, servers=('apache', 'go')):
    tables = {server: [] for server in servers}
    comparison = []
    gaps = 0
    for suite in suites:
        for server, table in tables.items():
            for num, (status, title, _) in data[server, suite].items():
                table.append(f'{suite}_tests.py#{num}\t{status}\t{title}\n')
        reference, target = (data[server, suite] for server in servers)
        if reference.keys() != target.keys():
            raise ValueError(f'Incomplete pair: {suite}')
        for num, (status, title, block) in target.items():
            baseline = reference[num][0]
            if baseline != status:
                print(f'{suite}_tests.py#{num}: {baseline} -> {status} ({title})')
                detail = diagnose(block) if status == 'FAIL' else ('status change', '-', '-', '-')
                gaps += 1
            else:
                detail = ('pass' if baseline == 'PASS' else 'excluded', '-', '-', '-')
            comparison.append((*detail, suite, num, baseline, status, title))
    for server, table in tables.items():
        (out / f'{server}.tsv').write_text(''.join(table))
    diff = difflib.unified_diff(*tables.values(), *(f'{server}.tsv' for server in servers))
    (out / 'results.diff').write_text(''.join(diff))
    with (out / 'comparison.tsv').open('w') as f:
        labels = ('Apache', 'Go') if servers == ('apache', 'go') else servers
        print('classification', 'wire', 'client', 'first error', 'test', *labels, 'title', sep='\t', file=f)
        for kind, wire, client, error, suite, num, baseline, status, title in sorted(comparison):
            print(kind, wire, client, error, f'{suite}_tests.py#{num}', baseline, status, title, sep='\t', file=f)
    print(f'{len(comparison)} tests; {gaps} status differences ({servers[0]} -> {servers[1]})')
    return int(gaps != 0)
