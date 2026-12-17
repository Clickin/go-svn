import contextlib
import io
import itertools
import tempfile
import unittest
from pathlib import Path

from report import report


class ReportTest(unittest.TestCase):
    def test_client_comparison(self):
        lanes = ('apache-client', 'go-client')
        data = {(lanes[0], 'basic'): {1: ('PASS', 'checkout', '')},
                (lanes[1], 'basic'): {1: ('FAIL', 'checkout', 'I: CMD: /tmp/bin-go/svn co URL wc')}}
        with tempfile.TemporaryDirectory() as tmp, contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(report(Path(tmp), ['basic'], data, lanes), 1)
            header, row = (Path(tmp) / 'comparison.tsv').read_text().splitlines()
            self.assertEqual(header.split('\t')[5:7], list(lanes))
            self.assertEqual(row.split('\t')[2], 'svn co')

    def test_all_status_changes(self):
        statuses = ('PASS', 'FAIL', 'XFAIL', 'XPASS', 'SKIP')
        block = "I: CMD: svn -m 'multi\nline' ci"
        with tempfile.TemporaryDirectory() as tmp:
            for a, b in itertools.product(statuses, repeat=2):
                data = {('apache', 'basic'): {1: (a, 'title', '')},
                        ('go', 'basic'): {1: (b, 'title', block)}}
                with self.subTest(a=a, b=b), contextlib.redirect_stdout(io.StringIO()) as output:
                    self.assertEqual(report(Path(tmp), ['basic'], data), int(a != b))
                    self.assertEqual(f'basic_tests.py#1: {a} -> {b}' in output.getvalue(), a != b)


if __name__ == '__main__':
    unittest.main()
