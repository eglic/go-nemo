# SPDX-License-Identifier: MIT

import tempfile
import unittest

import nemo


class NemoTestCase(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.conn = nemo.connect(self._tmp.name)

    def tearDown(self):
        self.conn.close()
        self._tmp.cleanup()

    def test_crud_and_result(self):
        self.conn.execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)")
        result = self.conn.execute("INSERT INTO t VALUES (?, ?)", (1, "a"))
        self.assertEqual(result.affected_rows, 1)
        result = self.conn.execute("SELECT id, v FROM t ORDER BY id")
        self.assertEqual(result.columns, ("id", "v"))
        self.assertEqual(result.fetchone(), (1, "a"))
        self.assertIsNone(result.fetchone())

    def test_transaction_commit_and_rollback(self):
        self.conn.execute("CREATE TABLE t (id INTEGER, v TEXT)")
        with self.conn.begin() as tx:
            tx.execute("INSERT INTO t VALUES (?, ?)", (1, "a"))
        row = self.conn.execute("SELECT COUNT(*) FROM t").fetchone()
        self.assertEqual(row, (1,))

        tx = self.conn.begin()
        tx.execute("INSERT INTO t VALUES (?, ?)", (2, "b"))
        tx.rollback()
        row = self.conn.execute("SELECT COUNT(*) FROM t").fetchone()
        self.assertEqual(row, (1,))

    def test_constraint_error(self):
        self.conn.execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)")
        self.conn.execute("INSERT INTO t VALUES (1, 'a')")
        with self.assertRaises(nemo.NemoError):
            self.conn.execute("INSERT INTO t VALUES (1, 'b')")

    def test_reopen(self):
        self.conn.execute("CREATE TABLE t (id INTEGER, v TEXT)")
        self.conn.execute("INSERT INTO t VALUES (1, 'a')")
        self.conn.close()
        self.conn = nemo.connect(self._tmp.name)
        row = self.conn.execute("SELECT v FROM t WHERE id = 1").fetchone()
        self.assertEqual(row, ("a",))


if __name__ == "__main__":
    unittest.main()
