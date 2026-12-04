/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <stdint.h>
#include <errno.h>
#include "vphone_restore_bridge.h"
static int loopback_endpoint(const char *value){
 if(!value||strncmp(value,"127.0.0.1:",10)!=0||strspn(value+10,"0123456789")!=strlen(value+10))return 0;
 char *end=NULL;unsigned long port=strtoul(value+10,&end,10);return end&&!*end&&end!=value+10&&port>0&&port<65536;
}
static int absolute_path(const char *value){
 if(!value||strpbrk(value,"\r\n"))return 0;
#ifdef _WIN32
 return (strlen(value)>2&&value[1]==':'&&(value[2]=='/'||value[2]=='\\'))||(value[0]=='\\'&&value[1]=='\\');
#else
 return value[0]=='/';
#endif
}
static void log_message(int level,const char *text,void *context){(void)context;fprintf(stderr,"[restore:%d] %s",level,text);fflush(stderr);}
static void progress(int step,double value,void *context){(void)context;fprintf(stderr,"SINAPIS_PROGRESS %d %.6f\n",step,value);fflush(stderr);}
int main(int argc,char **argv){
 if(argc==2&&strcmp(argv[1],"--help")==0){puts("sinapis-restore-core --restore-dir DIR --cache-dir DIR --ecid HEX --vusb 127.0.0.1:PORT --usbmux 127.0.0.1:PORT [--ticket FILE] [--shsh-only | --boot-ramdisk]");return 0;}
 struct vphone_restore_options options;memset(&options,0,sizeof(options));options.erase=true;options.log_cb=log_message;options.progress_cb=progress;
 const char *vusb=NULL,*mux=NULL;
 for(int i=1;i<argc;i++){
  if(strcmp(argv[i],"--shsh-only")==0){options.shsh_only=true;continue;}
  if(strcmp(argv[i],"--boot-ramdisk")==0){options.no_restore=true;continue;}
  if(i+1>=argc){fprintf(stderr,"missing argument\n");return 2;}
  const char *name=argv[i++],*value=argv[i];
  if(strcmp(name,"--restore-dir")==0)options.restore_dir=value;
  else if(strcmp(name,"--cache-dir")==0)options.cache_dir=value;
  else if(strcmp(name,"--ticket")==0)options.ticket_path=value;
  else if(strcmp(name,"--vusb")==0)vusb=value;
  else if(strcmp(name,"--usbmux")==0)mux=value;
  else if(strcmp(name,"--ecid")==0){char *end=NULL;errno=0;options.ecid=strtoull(value,&end,16);if(errno==ERANGE||!end||end==value||*end||!options.ecid||strspn(value,"0123456789abcdefABCDEFxX")!=strlen(value))return 2;}
  else{fprintf(stderr,"unknown argument: %s\n",name);return 2;}
 }
 if((options.no_restore&&options.shsh_only)||!options.restore_dir||!options.cache_dir||!options.ecid||!loopback_endpoint(vusb)||!loopback_endpoint(mux)||!absolute_path(options.restore_dir)||!absolute_path(options.cache_dir)||(options.ticket_path&&!absolute_path(options.ticket_path))){fprintf(stderr,"explicit restore paths, virtual transports, ECID and one operation are required\n");return 2;}
 char ecid[32];snprintf(ecid,sizeof(ecid),"%llx",(unsigned long long)options.ecid);
#ifdef _WIN32
 _putenv_s("SINAPIS_VUSB_ENDPOINT",vusb);_putenv_s("SINAPIS_VUSB_ECID",ecid);_putenv_s("USBMUXD_SOCKET_ADDRESS",mux);
#else
 setenv("SINAPIS_VUSB_ENDPOINT",vusb,1);setenv("SINAPIS_VUSB_ECID",ecid,1);setenv("USBMUXD_SOCKET_ADDRESS",mux,1);
#endif
 int result=vphone_restore_run(&options);if(result){fprintf(stderr,"restore result %d: %s\n",result,vphone_restore_error_string(result));return 1;}return 0;
}
