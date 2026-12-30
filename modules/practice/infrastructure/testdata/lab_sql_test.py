"""仅测试仓内固定的内存库夹具，不读取用户代码、真实数据库或宿主配置。"""

import io
from pathlib import Path
import runpy
import sqlite3
import sys
import unittest
from unittest.mock import patch

driver = runpy.run_path(str(Path(__file__).resolve().parents[1] / "lab_sql.py"))


def sample(mode, text, query, extra=None):
    """接收阶段、输入文本、固定查询及可选脚本字典，返回捕获的标准输出。数据库错误直接传给用例核对。"""
    files = {"main.sql": query, **(extra or {})}
    output = io.StringIO()

    def read(path, encoding):
        """按路径和编码返回当前夹具文本。未登记的文件或非 UTF-8 编码直接令测试失败。"""
        if encoding != "utf-8":
            raise ValueError(encoding)
        return files[str(path)]

    # 只替换当前测试的输入输出与文件读取。驱动自己负责新建和关闭内存连接，测试顺序不影响数据库内容。
    with patch.object(Path, "read_text", read), patch.object(sys, "argv", ["driver", mode, *(extra or {})]), patch.object(sys, "stdin", io.StringIO(text)), patch.object(sys, "stdout", output):
        driver["main"]()
    return output.getvalue()


class LabSQLTest(unittest.TestCase):
    """在真实 SQLite 内存连接上检查绑定、断言、授权与用例隔离。"""

    def test_input(self):
        """无参数和返回值。原文、空行、文本、空值或制表符输出不符时失败。"""
        text = "2   3\n\n'测试'\n"
        self.assertEqual(sample("run", text, "SELECT line_no, text, NULL FROM lab_lines ORDER BY line_no"), "1\t2   3\tNULL\n2\t\tNULL\n3\t'测试'\tNULL\n")
        self.assertEqual(sample("run", text, "SELECT SUM(CAST(value AS INTEGER)) FROM lab_input WHERE line_no=1"), "5\n")

    def test_checks(self):
        """无参数和返回值。构建只预检，执行要求断言结果恰好为一行一列的 1，其他情况失败。"""
        query = "SELECT SUM(CAST(value AS INTEGER)) AS total FROM lab_input;"
        files = {"test_main.sql": "SELECT total = 5 FROM lab_result;"}
        self.assertEqual(sample("build", "", query, files), "")
        self.assertIn("通过", sample("test", "2 3", query, files))
        with self.assertRaises(ValueError):
            sample("test", "-7 4", query, files)
        with self.assertRaises(ValueError):
            sample("test", "", query, {"test_rows.sql": "SELECT 1 UNION ALL SELECT 1"})

    def test_isolation(self):
        """无参数和返回值。新连接不得看到上一轮对象，附加库、修改环境和多语句入口须被拒绝。"""
        query = "SELECT * FROM fixture"
        self.assertEqual(sample("run", "", query, {"schema.sql": "CREATE TABLE fixture AS SELECT 9;"}), "9\n")
        with self.assertRaises(sqlite3.Error):
            sample("run", "", query)
        for statement in ("ATTACH DATABASE ':memory:' AS extra", "PRAGMA writable_schema=ON", "SELECT load_extension('disabled')"):
            with self.assertRaises(ValueError):
                sample("run", "", "SELECT 1", {"schema.sql": statement})
        with self.assertRaises(sqlite3.Error):
            sample("run", "", "SELECT 1; SELECT 2;")


if __name__ == "__main__":
    unittest.main()
