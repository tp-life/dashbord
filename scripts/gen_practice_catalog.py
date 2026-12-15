#!/usr/bin/env python3
"""Regenerates internal/modules/practice/data/builtin_catalog.json (built-in problem lists).

Reads the public study plans of leetcode.cn: list membership and problem metadata only, no
statements. Run from the repository root.
"""
import json
import time
import urllib.request

PLANS = [
    ("lc:hot100", "top-100-liked", "LeetCode Hot 100", 100),
    ("lc:top150", "top-interview-150", "面试经典 150 题", 150),
    ("lc:lcr", "coding-interviews", "剑指 Offer (LCR)", 75),
]
QUERY = """query studyPlanDetail($slug: String!) { studyPlanV2Detail(planSlug: $slug) { planSubGroups { questions {
  titleSlug title translatedTitle questionFrontendId difficulty paidOnly topicTags { name nameTranslated } } } } }"""

lists, problems = [], {}
for list_id, plan, name, expected in PLANS:
    req = urllib.request.Request(
        "https://leetcode.cn/graphql/",
        data=json.dumps({"query": QUERY, "variables": {"slug": plan}}).encode(),
        headers={"Content-Type": "application/json", "Referer": "https://leetcode.cn/", "User-Agent": "Mozilla/5.0 (compatible; Dashbord/1.0)"},
    )
    with urllib.request.urlopen(req, timeout=20) as resp:
        groups = json.load(resp)["data"]["studyPlanV2Detail"]["planSubGroups"]
    slugs = []
    for q in (q for g in groups for q in g["questions"]):
        slugs.append(q["titleSlug"])
        problems[q["titleSlug"]] = {
            "slug": q["titleSlug"],
            "frontend_id": q["questionFrontendId"],
            "title": q["title"],
            "title_cn": q["translatedTitle"] or q["title"],
            "difficulty": q["difficulty"].capitalize(),
            "tags": [t["nameTranslated"] or t["name"] for t in q["topicTags"]],
            "paid_only": q["paidOnly"],
        }
    if len(slugs) != expected or len(set(slugs)) != expected:
        raise SystemExit(f"{plan}: expected {expected} problems, got {len(set(slugs))}")
    lists.append({"id": list_id, "name": name, "kind": "builtin", "slugs": slugs})
    time.sleep(1)

with open("internal/modules/practice/data/builtin_catalog.json", "w", encoding="utf-8") as f:
    f.write('{"lists":[\n' + ",\n".join(json.dumps(x, ensure_ascii=False) for x in lists))
    f.write('\n],"problems":[\n' + ",\n".join(json.dumps(problems[s], ensure_ascii=False) for s in sorted(problems)) + "\n]}\n")
print(len(problems), "problems,", sum(p["paid_only"] for p in problems.values()), "paid")
