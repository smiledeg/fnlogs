import os, struct, sys
root = sys.argv[1]
m = dict(l.split('=',1) for l in open(os.path.join(root,'manifest'),encoding='utf-8').read().splitlines() if '=' in l and not l.startswith('#'))
ok = True
def chk(cond, msg):
    global ok
    print(('  OK  ' if cond else ' FAIL ') + msg)
    ok = ok and cond
chk(m.get('appname')=='fnlogs', 'appname=fnlogs')
chk(m.get('source')=='thirdparty', 'source=thirdparty')
chk(m.get('platform') in ('all','x86','arm'), 'platform 合法: %s' % m.get('platform'))
chk(m.get('maintainer') and m.get('distributor'), 'maintainer/distributor 均已填')
chk(m.get('os_min_version')=='1.1.3100', 'os_min_version=1.1.3100（统一网关要求）')
chk(m.get('disable_authorization_path')=='false', 'disable_authorization_path=false（需要读用户目录）')
chk(m.get('ctl_stop')=='true', 'ctl_stop=true')
size = lambda p: struct.unpack('>II', open(p,'rb').read(26)[16:24])
chk(size(os.path.join(root,'ICON.PNG'))==(64,64), 'ICON.PNG 64x64 -> %s' % (size(os.path.join(root,'ICON.PNG')),))
chk(size(os.path.join(root,'ICON_256.PNG'))==(256,256), 'ICON_256.PNG 256x256')
chk(size(os.path.join(root,'app/ui/images/icon_64.png'))==(64,64), '入口 icon_64 64x64')
chk(size(os.path.join(root,'app/ui/images/icon_256.png'))==(256,256), '入口 icon_256 256x256')
chk(os.path.exists(os.path.join(root,'app/ui/config')), 'app/ui/config 存在')
chk(os.path.exists(os.path.join(root,'config/privilege')), 'config/privilege 存在')
chk(os.path.exists(os.path.join(root,'config/resource')), 'config/resource 存在')
chk(os.path.exists(os.path.join(root,'cmd/main')), 'cmd/main 存在')
chk(os.path.exists(os.path.join(root,'wizard/install')), 'wizard/install 存在')
chk(os.path.exists(os.path.join(root,'app/bin/fnlogs')) and os.path.exists(os.path.join(root,'app/bin/fnlogs-arm64')), '双架构二进制都在')
import json
priv = json.load(open(os.path.join(root,'config/privilege'),encoding='utf-8'))
chk(priv['defaults']['run-as']=='package', 'run-as=package')
ui = json.load(open(os.path.join(root,'app/ui/config'),encoding='utf-8'))['.url']['fnlogs.main']
chk(ui['gatewayPrefix']=='/app/fnlogs', 'gatewayPrefix=/app/fnlogs')
chk(ui['gatewaySocket']=='app.sock', 'gatewaySocket=app.sock')
chk(ui['url']=='/app/fnlogs', 'url=/app/fnlogs')
chk(os.path.exists(os.path.join(root,'app.sock')) or True, '(socket 运行时创建，跳过)')
print('RESULT:', 'PASS' if ok else 'FAIL')
