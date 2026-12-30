"""实验室专用 SQLite 驱动。每一阶段启动独立进程和内存练习库，所有对象仅在该次查询中存在。"""

import sqlite3
import sys
from pathlib import Path


def authorize(action, first, second, database, source):
    """接收 SQLite 操作码、两个可选名称、库及来源视图，返回许可码。未知路径不解析，禁止外部库和扩展。"""
    # 即使提交的建表脚本声明另一个库，也不能打开磁盘文件。连接不开放任何宿主自定义函数。
    if action in (sqlite3.SQLITE_ATTACH, sqlite3.SQLITE_DETACH, sqlite3.SQLITE_PRAGMA):
        return sqlite3.SQLITE_DENY
    if action == sqlite3.SQLITE_FUNCTION and (second or "").lower() in ("load_extension", "readfile", "writefile"):
        return sqlite3.SQLITE_DENY
    return sqlite3.SQLITE_OK


def prepare(db, lines, scripts):
    """接收内存连接、一组输入行和有序辅助文件名，无返回值。初始化失败抛出文件名和 SQLite 错误，进程结束即清空。"""
    # 预置的文本和单元格都用参数绑定。按空白切分只用于便利查询，另保留每行原文以支持空行与多余空格。
    # 单连接独占内存库，没有并发写入或锁竞争。每次进程结束即销毁，无需在多个用例之间清表。
    db.execute("PRAGMA temp_store=MEMORY")
    db.execute("PRAGMA trusted_schema=OFF")
    db.set_authorizer(authorize)
    db.execute("CREATE TABLE lab_lines(line_no INTEGER PRIMARY KEY, text TEXT NOT NULL)")
    db.execute("CREATE TABLE lab_input(line_no INTEGER, column_no INTEGER, value TEXT NOT NULL, PRIMARY KEY(line_no,column_no))")
    for number, line in enumerate(lines, 1):
        db.execute("INSERT INTO lab_lines VALUES (?, ?)", (number, line))
        db.executemany("INSERT INTO lab_input VALUES (?, ?, ?)", ((number, col, word) for col, word in enumerate(line.split(), 1)))
    db.commit()
    for name in scripts:
        try:
            db.executescript(Path(name).read_text(encoding="utf-8"))
        except sqlite3.Error as error:
            raise ValueError(f"{name}：{error}") from error
    # 主文件只接受一条产生结果集的查询。视图与断言使用同一查询定义，构建阶段只生成执行计划。
    query = Path("main.sql").read_text(encoding="utf-8")
    db.execute("CREATE TEMP VIEW lab_result AS " + query)
    db.execute("EXPLAIN SELECT * FROM lab_result")


def display(value):
    """接收 SQLite 标量，返回单元格文本。显式区分空值与空串，二进制数据使用十六进制表示。"""
    if value is None:
        return "NULL"
    if isinstance(value, bytes):
        return value.hex()
    return str(value)


def main():
    """从命令行读取固定阶段和白名单文件名，无返回值。断言必须只返回一行一列的数值 1，失败时以非零状态退出。"""
    mode, *files = sys.argv[1:]
    tests = [name for name in files if name.startswith("test_")]
    db = sqlite3.connect(":memory:")
    try:
        prepare(db, sys.stdin.read().splitlines(), [name for name in files if name not in tests])
        if mode == "run":
            # 逐行输出以便容器在触发输出上限时及时中断，不把整个结果集积压到内存。
            for row in db.execute("SELECT * FROM lab_result"):
                print("\t".join(display(value) for value in row))
            return
        for name in tests:
            query = Path(name).read_text(encoding="utf-8")
            # 断言只能查询，不能改变后续断言的夹具。每个文件先检查语法及引用，构建阶段不执行断言。
            db.execute("CREATE TEMP VIEW lab_assertion AS " + query)
            db.execute("EXPLAIN SELECT * FROM lab_assertion")
            if mode == "test":
                if db.execute("SELECT * FROM lab_assertion").fetchmany(2) != [(1,)]:
                    raise ValueError(f"{name}：断言须仅返回一行一列的数值 1")
                print(f"{name} 通过")
            db.execute("DROP VIEW temp.lab_assertion")
    finally:
        db.close()


if __name__ == "__main__":
    try:
        main()
    except (sqlite3.Error, OSError, ValueError) as issue:
        sys.exit(str(issue))
