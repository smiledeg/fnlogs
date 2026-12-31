#!/usr/bin/env python3
"""把 post/日志中心-发帖.md 转成可直接粘进富文本编辑器的 HTML。

只支持我们这篇稿子用到的语法子集：标题、段落、列表、表格、代码块、引用、分隔线、
行内 bold / code / 链接 / 图片。够用且不会引入意外结构。
"""
import re
import sys
import html
import pathlib

SRC = pathlib.Path(sys.argv[1])
DST = pathlib.Path(sys.argv[2])

lines = SRC.read_text(encoding='utf-8').splitlines()

def inline(t: str) -> str:
    out = html.escape(t, quote=False)
    # 图片 ![alt](src)
    out = re.sub(r'!\[([^\]]*)\]\(([^)]+)\)', r'<img src="\2" alt="\1" style="max-width:100%">', out)
    # 链接 [text](url)
    out = re.sub(r'\[([^\]]+)\]\(([^)]+)\)', r'<a href="\2">\1</a>', out)
    # 裸链接 <http://...>
    out = re.sub(r'&lt;(https?://[^&\s]+)&gt;', r'<a href="\1">\1</a>', out)
    # 粗体
    out = re.sub(r'\*\*([^*]+)\*\*', r'<strong>\1</strong>', out)
    # 行内代码
    out = re.sub(r'`([^`]+)`', r'<code>\1</code>', out)
    return out

blocks = []
i = 0
n = len(lines)
while i < n:
    ln = lines[i]
    stripped = ln.strip()

    if not stripped:
        i += 1
        continue

    # 代码块
    if stripped.startswith('```'):
        i += 1
        buf = []
        while i < n and not lines[i].strip().startswith('```'):
            buf.append(lines[i])
            i += 1
        i += 1
        blocks.append('<pre style="background:#f6f8fa;padding:12px;border-radius:8px;overflow:auto;'
                      'font-size:13px;line-height:1.5"><code>' +
                      html.escape('\n'.join(buf)) + '</code></pre>')
        continue

    # 表格
    if stripped.startswith('|') and i + 1 < n and re.match(r'^\|[\s:|-]+\|$', lines[i + 1].strip()):
        header = [c.strip() for c in stripped.strip('|').split('|')]
        i += 2
        rows = []
        while i < n and lines[i].strip().startswith('|'):
            rows.append([c.strip() for c in lines[i].strip().strip('|').split('|')])
            i += 1
        th = ''.join(f'<th style="border:1px solid #d0d7de;padding:6px 10px;background:#f6f8fa;text-align:left">'
                     f'{inline(c)}</th>' for c in header)
        trs = ''.join('<tr>' + ''.join(
            f'<td style="border:1px solid #d0d7de;padding:6px 10px">{inline(c)}</td>' for c in row) + '</tr>'
            for row in rows)
        blocks.append(f'<table style="border-collapse:collapse;width:100%;font-size:14px"><thead><tr>{th}</tr></thead>'
                      f'<tbody>{trs}</tbody></table>')
        continue

    # 标题
    m = re.match(r'^(#{1,6})\s+(.*)$', stripped)
    if m:
        level = len(m.group(1))
        text = inline(m.group(2))
        sizes = {1: 28, 2: 22, 3: 18, 4: 16}
        blocks.append(f'<h{level} style="font-size:{sizes.get(level, 15)}px;margin:24px 0 10px">{text}</h{level}>')
        i += 1
        continue

    # 分隔线
    if re.match(r'^-{3,}$', stripped):
        blocks.append('<hr style="border:0;border-top:1px solid #e5e7eb;margin:22px 0">')
        i += 1
        continue

    # 引用
    if stripped.startswith('>'):
        buf = []
        while i < n and lines[i].strip().startswith('>'):
            buf.append(lines[i].strip().lstrip('>').strip())
            i += 1
        blocks.append('<blockquote style="border-left:3px solid #d0d7de;margin:12px 0;padding:6px 14px;color:#57606a">'
                      + inline(' '.join(buf)) + '</blockquote>')
        continue

    # 有序列表
    if re.match(r'^\d+\.\s', stripped):
        items = []
        while i < n and re.match(r'^\d+\.\s', lines[i].strip()):
            items.append(re.sub(r'^\d+\.\s+', '', lines[i].strip()))
            i += 1
        blocks.append('<ol style="margin:10px 0;padding-left:24px">' +
                      ''.join(f'<li style="margin:4px 0">{inline(x)}</li>' for x in items) + '</ol>')
        continue

    # 无序列表
    if re.match(r'^[-*]\s', stripped):
        items = []
        while i < n and re.match(r'^[-*]\s', lines[i].strip()):
            items.append(re.sub(r'^[-*]\s+', '', lines[i].strip()))
            i += 1
        blocks.append('<ul style="margin:10px 0;padding-left:24px">' +
                      ''.join(f'<li style="margin:4px 0">{inline(x)}</li>' for x in items) + '</ul>')
        continue

    # 普通段落（合并连续行）
    buf = [stripped]
    i += 1
    while i < n and lines[i].strip() and not re.match(
            r'^(#{1,6}\s|[-*]\s|\d+\.\s|\||>|```|-{3,}$)', lines[i].strip()):
        buf.append(lines[i].strip())
        i += 1
    text = ' '.join(buf)
    cls = ' style="font-size:15px;line-height:1.9;margin:12px 0"'
    # 纯图片段落不加排版（避免出现空行）
    if re.fullmatch(r'!\[[^\]]*\]\([^)]+\)', text):
        blocks.append(f'<p style="margin:14px 0;text-align:center">{inline(text)}</p>')
    else:
        blocks.append(f'<p{cls}>{inline(text)}</p>')

body = '\n'.join(blocks)
doc = f'''<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>日志中心 · 发帖稿（富文本粘贴版）</title>
<style>body{{max-width:860px;margin:40px auto;padding:0 24px;font-family:-apple-system,"Segoe UI","Microsoft YaHei",sans-serif;color:#1f2328;background:#fff}}code{{background:#f6f8fa;padding:1px 5px;border-radius:4px;font-size:13px}}</style>
</head><body>
{body}
</body></html>'''

DST.parent.mkdir(parents=True, exist_ok=True)
DST.write_text(doc, encoding='utf-8')
print('wrote', DST, len(doc), 'bytes')
