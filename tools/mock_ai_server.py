import json, re
from http.server import BaseHTTPRequestHandler, HTTPServer

class H(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass
    def do_GET(self):
        # /v1/models（OpenAI 兼容列表）；错误 Key 返回 401 便于测试提示
        if self.path.rstrip('/').endswith('/models'):
            if self.headers.get('Authorization') != 'Bearer sk-mock-1234567890':
                raw = json.dumps({'error': {'message': 'invalid api key', 'type': 'authentication_error'}}).encode()
                self.send_response(401)
            else:
                raw = json.dumps({'object': 'list', 'data': [{'id': 'qwen2.5:7b'}, {'id': 'deepseek-chat'}, {'id': 'mock-model'}]}).encode()
                self.send_response(200)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Content-Length', str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return
        self.send_response(404)
        self.end_headers()

    def do_POST(self):
        n = int(self.headers.get('Content-Length', 0))
        body = json.loads(self.rfile.read(n) or b'{}')
        auth = self.headers.get('Authorization', '')
        msgs = body.get('messages', [])
        user = msgs[-1]['content'] if msgs else ''
        m = re.search(r'请只回复两个字母：OK', user)
        if m:
            reply = 'OK'
        elif '## 快速判断' in user:
            reply = ('## 快速判断\n\n模拟模型看到告警与时间窗日志样本：主要是设备接口或地址下发类报错重复出现。\n\n'
                     '## 可能原因\n\n1. 上行链路/PPPoE 会话抖动导致 DHCPv6-PD 前缀续租失败。\n'
                     '2. 接口重新协商期间 LAN 侧地址短暂缺失。\n\n'
                     '## 处置建议\n\n1. 检查 WAN 口物理链路与光功率。\n2. 在设备侧查看 `logread | grep -i ia_pd` 近期记录。\n'
                     '3. 若持续超过 30 分钟，重启上下游拨号后复测。')
        elif '## 总体判断' in user:
            reply = ('## 总体判断\n\n模拟模型基于统计判断：日志量平稳，异常集中在单台设备的重复报错，没有发现全局性故障迹象。\n\n'
                     '## 重点问题\n\n1. **路由器 IPv6 前缀下发失败**：`wan6` 重复出现 `No Binding`（占重复榜前列），'
                     '通常是上级 DHCPv6 服务器未分配前缀或 PPPoE 重拨后未恢复。建议检查上游光猫/运营商的 IPv6-PD 状态，'
                     '或暂时关闭该接口的 PD 请求以消除刷屏。\n'
                     '2. **个别设备日志偏多**：可对该设备开启静音或降低告警阈值。\n\n'
                     '## 建议关注\n\n1. 连续观察 3 天该告警是否回落。\n2. 给该类日志配置一条 5 分钟阈值的告警规则。')
        else:
            reply = '## 总体判断\n\n模拟模型回复：已收到日志数据（%d 字符）。\n' % len(user)
        out = {
            'id': 'mock-1', 'object': 'chat.completion', 'model': body.get('model', 'mock'),
            'choices': [{'index': 0, 'message': {'role': 'assistant', 'content': reply}, 'finish_reason': 'stop'}],
            'usage': {'prompt_tokens': len(user) // 3, 'completion_tokens': len(reply) // 3, 'total_tokens': 0},
        }
        raw = json.dumps(out).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)
        with open('/tmp/mock_ai.log', 'a') as f:
            f.write('AUTH=%s user_len=%d digest=%s\n' % (auth, len(user), user[:120].replace('\n', ' ')))

HTTPServer(('127.0.0.1', 18080), H).serve_forever()
