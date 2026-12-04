/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include "sinapis_vusb.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <inttypes.h>
int main(int argc,char **argv){
 if(argc!=4||strcmp(argv[1],"probe")!=0){fprintf(stderr,"usage: sinapis-restore probe 127.0.0.1:PORT EXPECTED_ECID_HEX\n");return 2;}
 char *end=NULL;uint64_t expected=strtoull(argv[3],&end,16);if(!expected||!end||*end||strspn(argv[3],"0123456789abcdefABCDEFxX")!=strlen(argv[3])){fprintf(stderr,"invalid expected ECID\n");return 2;}
 sinapis_vusb *usb=NULL;int error=sinapis_vusb_open(&usb,argv[2],5000);if(error){fprintf(stderr,"vusb connection failed: %d\n",error);return 1;}
 unsigned char descriptor[18];error=sinapis_vusb_control(usb,0x80,6,0x100,0,descriptor,sizeof(descriptor),5000);
 if(error!=18||descriptor[0]!=18||descriptor[1]!=1||descriptor[8]!=0xac||descriptor[9]!=5){fprintf(stderr,"invalid Apple USB descriptor\n");sinapis_vusb_close(usb);return 1;}
 char serial[256]={0};error=sinapis_vusb_string(usb,descriptor[16],serial,sizeof(serial),5000);sinapis_vusb_close(usb);
 char *ecid=strstr(serial,"ECID:");if(error<0||!ecid){fprintf(stderr,"missing virtual ECID\n");return 1;}
 uint64_t actual=strtoull(ecid+5,&end,16);if(actual!=expected){fprintf(stderr,"virtual ECID mismatch\n");return 1;}
 unsigned mode=descriptor[10]|((unsigned)descriptor[11]<<8);
 printf("{\"ecid\":\"%016" PRIx64 "\",\"usb_product\":%u,\"transport\":\"vusb\"}\n",actual,mode);return 0;
}
