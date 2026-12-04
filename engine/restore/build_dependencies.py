#!/usr/bin/env python3
"""Build pinned portable restore dependencies into an isolated prefix.

Run inside MSYS2 clang64 or Linux with autotools, C/C++, CMake, pkg-config,
OpenSSL, libcurl and zlib development packages. Never installs system packages.
"""
from pathlib import Path
import hashlib,json,os,re,shlex,subprocess,sys,tarfile,urllib.request

root=Path(__file__).resolve().parent
work=Path(sys.argv[1]).resolve();prefix=Path(sys.argv[2]).resolve()
work.mkdir(parents=True,exist_ok=True);prefix.mkdir(parents=True,exist_ok=True)
manifest=json.loads((root/'dependencies.json').read_text())
entries={item['name']:item for item in manifest}
env=dict(os.environ)
env['PATH']=str(prefix/'bin')+os.pathsep+env.get('PATH','')
env['PKG_CONFIG_PATH']=str(prefix/'lib/pkgconfig')+os.pathsep+env.get('PKG_CONFIG_PATH','')
env['CFLAGS']='-O2 -fPIC'
env.setdefault('CMAKE_GENERATOR','Ninja')
configure_prefix=str(prefix)
msys_bash=None
if sys.platform=='win32':
 configure_prefix=subprocess.check_output(['cygpath','-u',str(prefix)],text=True).strip()
 msys_bash=Path(sys.executable).resolve().parents[2]/'usr/bin/bash.exe'
 if not msys_bash.is_file():raise SystemExit('MSYS2 bash is required beside the selected CLANG64 Python')
 # aclocal consumes colon-separated POSIX paths; a native D:/ prefix is split.
 env['ACLOCAL_PATH']='/clang64/share/aclocal:/usr/share/aclocal'
 env['M4PATH']='/usr/share/autoconf'
for name in ['libplist','libimobiledevice-glue','libusbmuxd','libtatsu','libimobiledevice','lzfse']:
 item=entries[name];archive=work/(name+'.tar.gz');source=work/name
 if not archive.is_file() or hashlib.sha256(archive.read_bytes()).hexdigest()!=item['sha256']:
  with urllib.request.urlopen(item['url'],timeout=30) as response:data=response.read(16*1024*1024+1)
  if len(data)>16*1024*1024 or hashlib.sha256(data).hexdigest()!=item['sha256']:raise SystemExit('source hash mismatch: '+name)
  archive.write_bytes(data)
 if not source.is_dir():
  source.mkdir()
  with tarfile.open(archive) as package:
   for member in package.getmembers():
    parts=member.name.split('/',1)
    if len(parts)!=2 or not parts[1]:continue
    member.name=parts[1];package.extract(member,source,filter='data')
 marker=source/'.sinapis-built'
 marker_value=str(prefix)
 if name=='libtatsu':
  tss=source/'src/tss.c'
  text=tss.read_text(encoding='utf-8')
  text=text.replace('/* disable SSL verification to allow download from untrusted https locations */','/* Sinapis requires authenticated HTTPS ticket requests. */')
  text=text.replace('curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 0);','curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 1L);\n\t\tcurl_easy_setopt(handle, CURLOPT_SSL_VERIFYHOST, 2L);')
  text=text.replace('"http://gs.apple.com','"https://gs.apple.com')
  tss.write_text(text,encoding='utf-8')
  marker_value+='\ntls-verified-v1'
 if marker.is_file() and marker.read_text()==marker_value:continue
 if name=='lzfse':
  commands=[['cmake','-S',str(source),'-B',str(source/'build'),'-DCMAKE_BUILD_TYPE=Release','-DCMAKE_POLICY_VERSION_MINIMUM=3.5','-DBUILD_SHARED_LIBS=OFF','-DCMAKE_INSTALL_PREFIX='+str(prefix)],['cmake','--build',str(source/'build'),'--parallel','1'],['cmake','--install',str(source/'build')]]
 else:
  match=re.search(r'^Version ([0-9]+\.[0-9]+\.[0-9]+)',(source/'NEWS').read_text(),re.M)
  if not match:raise SystemExit('cannot resolve upstream source version: '+name)
  version=match.group(1)+'-sinapis-'+item['commit'][:8]
  (source/'.tarball-version').write_text(version+'\n')
  args=['sh','autogen.sh','--prefix='+configure_prefix,'--disable-shared','--enable-static']
  if name=='libplist':args+=['--without-cython','--without-tools','--without-tests']
  if name=='libimobiledevice':args+=['--without-cython','--without-readline','--disable-wireless-pairing']
  env['RELEASE_VERSION']=version
  commands=[['autoreconf','--force','--install'],['sh','configure']+args[2:],['make','-j1'],['make','install']]
 log=work/(name+'.build.log')
 with log.open('w') as output:
  for command in commands:
   # Native Windows Python cannot CreateProcess an extensionless MSYS
   # script such as autoreconf. Let the configured MSYS shell resolve it.
   invocation = [str(msys_bash), '-c', shlex.join(command)] if sys.platform == 'win32' and name != 'lzfse' else command
   print('Building '+name+': '+shlex.join(invocation),flush=True)
   result=subprocess.run(invocation,cwd=source,env=env,stdout=output,stderr=subprocess.STDOUT)
   if result.returncode:
    output.flush();print('\n'.join(log.read_text(errors='replace').splitlines()[-40:]));raise SystemExit(name+' build failed')
 marker.write_text(marker_value)
 print(name+' built from '+item['commit'],flush=True)
print(prefix)
