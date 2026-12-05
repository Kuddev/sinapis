/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <inttypes.h>
#include <stdatomic.h>
#include <time.h>
#ifdef _WIN32
#include <windows.h>
#else
#include <unistd.h>
#endif
static atomic_int event_seen;
static atomic_int transition_mode;
static int transitions;
static void pause_poll(void) {
#ifdef _WIN32
 Sleep(50);
#else
 struct timespec pause={0,50000000}; nanosleep(&pause,NULL);
#endif
}

#include "libirecovery.h"
static void on_device(const irecv_device_event_t *event, void *user_data);
int main(int argc,char **argv){
 transitions=argc==4&&strcmp(argv[1],"--transitions")==0;
 int events=argc==4&&(strcmp(argv[1],"--events")==0||transitions);
 if(events){argv++;argc--;}
 if(argc!=3){fprintf(stderr,"usage: sinapis-irecovery-probe 127.0.0.1:PORT EXPECTED_ECID_HEX\n");return 2;}
 char *end=NULL;uint64_t expected=strtoull(argv[2],&end,16);if(!expected||!end||*end)return 2;
#ifdef _WIN32
 if(_putenv_s("SINAPIS_VUSB_ENDPOINT",argv[1])!=0)return 2;
#else
 if(setenv("SINAPIS_VUSB_ENDPOINT",argv[1],1)!=0)return 2;
#endif
 if(events){
#ifdef _WIN32
  _putenv_s("SINAPIS_VUSB_ECID",argv[2]);
#else
  setenv("SINAPIS_VUSB_ECID",argv[2],1);
#endif
  irecv_device_event_context_t subscription=NULL;
  if(irecv_device_event_subscribe(&subscription,on_device,NULL)!=IRECV_E_SUCCESS)return 1;
  if(transitions){
   /* The restore worker observes callbacks asynchronously. Both states must
    * remain observable when it wakes after a device notification. */
   int observed_remove=0;
   for(int i=0;i<100;i++){
    pause_poll();
    int state=atomic_load(&transition_mode);
    if(state==2)observed_remove=1;
    if(state==3)break;
   }
   int success=observed_remove&&atomic_load(&transition_mode)==3;
   irecv_device_event_unsubscribe(subscription);
   return success?0:1;
  }
  for(int i=0;i<50&&!atomic_load(&event_seen);i++){
#ifdef _WIN32
   Sleep(100);
#else
   struct timespec pause={0,100000000}; nanosleep(&pause,NULL);
#endif
  }
  irecv_device_event_unsubscribe(subscription);
  return atomic_load(&event_seen)?0:1;
 }
 irecv_client_t client=NULL;
 irecv_error_t error=irecv_open_with_ecid(&client,expected);
 if(error!=IRECV_E_SUCCESS){fprintf(stderr,"virtual recovery probe failed: %d\n",error);return 1;}
 const struct irecv_device_info *info=irecv_get_device_info(client);
 int mode=0;irecv_get_mode(client,&mode);
 printf("{\"ecid\":\"%016" PRIx64 "\",\"usb_product\":%d,\"transport\":\"libirecovery-vusb\"}\n",info->ecid,mode);
 irecv_close(client);return 0;
}

static void on_device(const irecv_device_event_t *event, void *user_data){
 (void)user_data;
 if(transitions){
  if(event->type==IRECV_DEVICE_REMOVE)atomic_store(&transition_mode,2);
  else if(event->type==IRECV_DEVICE_ADD){
   if(event->mode==IRECV_K_DFU_MODE)atomic_store(&transition_mode,1);
   else if(event->mode==IRECV_K_RECOVERY_MODE_2)atomic_store(&transition_mode,3);
  }
  return;
 }
 if(event->type==IRECV_DEVICE_ADD){
  printf("{\"ecid\":\"%016" PRIx64 "\",\"usb_product\":%d,\"transport\":\"libirecovery-vusb-event\"}\n",event->device_info->ecid,event->mode);
  atomic_store(&event_seen,1);
 }
}
