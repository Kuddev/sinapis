/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include "sinapis_vusb.h"
#include <stdlib.h>
#include <string.h>
#include <stdio.h>
#include <errno.h>
#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
typedef SOCKET socket_type;
#define BAD_SOCKET INVALID_SOCKET
#define close_socket closesocket
static uint64_t now_ms(void) { return GetTickCount64(); }
static void pause_ms(void) { Sleep(1); }
#else
#include <sys/socket.h>
#include <sys/select.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <arpa/inet.h>
#include <unistd.h>
#include <fcntl.h>
#include <time.h>
typedef int socket_type;
#define BAD_SOCKET (-1)
#define close_socket close
static uint64_t now_ms(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC,&t); return (uint64_t)t.tv_sec*1000+(uint64_t)t.tv_nsec/1000000; }
static void pause_ms(void) { struct timespec t={0,1000000}; nanosleep(&t,NULL); }
#endif
#define MAX_FRAME 65536u
#define MAX_PAYLOAD (MAX_FRAME-6u)
struct sinapis_vusb { socket_type socket; unsigned char remainder[MAX_FRAME]; size_t remainder_size; uint8_t remainder_ep; };
static uint16_t le16(const unsigned char *p) { return (uint16_t)(p[0]|((uint16_t)p[1]<<8)); }
static uint32_t le32(const unsigned char *p) { return (uint32_t)p[0]|((uint32_t)p[1]<<8)|((uint32_t)p[2]<<16)|((uint32_t)p[3]<<24); }
static void put16(unsigned char *p,uint16_t n) { p[0]=(unsigned char)n; p[1]=(unsigned char)(n>>8); }
static void put32(unsigned char *p,uint32_t n) { p[0]=(unsigned char)n; p[1]=(unsigned char)(n>>8); p[2]=(unsigned char)(n>>16); p[3]=(unsigned char)(n>>24); }
static int invalid(sinapis_vusb *v,int error) { if (v->socket!=BAD_SOCKET) { close_socket(v->socket); v->socket=BAD_SOCKET; } return error; }
static int ready(sinapis_vusb *v,int writeable,uint64_t deadline) {
 for (;;) {
  uint64_t now=now_ms(); if (now>=deadline) return SINAPIS_USB_TIMEOUT;
  uint64_t left=deadline-now;
  struct timeval wait; wait.tv_sec=(long)(left/1000); wait.tv_usec=(long)((left%1000)*1000);
  fd_set set; FD_ZERO(&set); FD_SET(v->socket,&set);
  int result=select((int)(v->socket+1),writeable?NULL:&set,writeable?&set:NULL,NULL,&wait);
  if (result>0) return 0;
  if (result==0) return SINAPIS_USB_TIMEOUT;
#ifndef _WIN32
  if (errno==EINTR) continue;
#endif
  return SINAPIS_USB_IO;
 }
}
static int transfer(sinapis_vusb *v,unsigned char *data,size_t length,int writeable,uint64_t deadline) {
 while (length) {
  int result=ready(v,writeable,deadline); if (result) return invalid(v,result);
#ifdef MSG_NOSIGNAL
  int flags=writeable?MSG_NOSIGNAL:0;
#else
  int flags=0;
#endif
  int n=writeable?(int)send(v->socket,(const char*)data,(int)length,flags):(int)recv(v->socket,(char*)data,(int)length,0);
  if (n<=0) {
#ifndef _WIN32
   if (n<0&&(errno==EINTR||errno==EAGAIN||errno==EWOULDBLOCK)) continue;
#else
   if (n<0&&WSAGetLastError()==WSAEWOULDBLOCK) continue;
#endif
   return invalid(v,SINAPIS_USB_IO);
  }
  data+=n; length-=(size_t)n;
 }
 return 0;
}
static int request(sinapis_vusb *v,uint8_t endpoint,uint8_t kind,const unsigned char *payload,size_t size,unsigned char *out,size_t capacity,uint8_t expected,unsigned timeout_ms) {
 if (!v||v->socket==BAD_SOCKET||size>MAX_PAYLOAD||timeout_ms==0||timeout_ms>3600000) return SINAPIS_USB_INVALID;
 uint64_t deadline=now_ms()+timeout_ms;
 unsigned char header[6]; put32(header,(uint32_t)size); header[4]=endpoint; header[5]=kind;
 for (;;) {
  int error=transfer(v,header,sizeof(header),1,deadline); if(error) return error;
  if(size) { error=transfer(v,(unsigned char*)payload,size,1,deadline); if(error)return error; }
  for (;;) {
   error=transfer(v,header,4,0,deadline); if(error)return error;
   uint32_t length=le32(header); if(length==0)continue;
   if(length<2||length>MAX_FRAME)return invalid(v,SINAPIS_USB_INVALID);
   unsigned char response[MAX_FRAME]; error=transfer(v,response,length,0,deadline);if(error)return error;
   if(response[0]==6)return invalid(v,SINAPIS_USB_RESET);
   if(response[1]!=endpoint)return invalid(v,SINAPIS_USB_INVALID);
   if(response[0]==2)return SINAPIS_USB_STALL;
   if(response[0]==3){pause_ms();break;}
   if(response[0]!=expected)return invalid(v,SINAPIS_USB_INVALID);
   size_t count=length-2;
   if(count>capacity)return invalid(v,SINAPIS_USB_INVALID);
   if(count)memcpy(out,response+2,count);
   return (int)count;
  }
 }
}
int sinapis_vusb_open(sinapis_vusb **out,const char *endpoint,unsigned timeout_ms) {
 if(!out||!endpoint||strncmp(endpoint,"127.0.0.1:",10)!=0||timeout_ms==0||timeout_ms>60000)return SINAPIS_USB_INVALID;
 *out=NULL; char *end=NULL; unsigned long port=strtoul(endpoint+10,&end,10);
 if(!end||end==endpoint+10||*end||port==0||port>65535||strspn(endpoint+10,"0123456789")!=strlen(endpoint+10))return SINAPIS_USB_INVALID;
#ifdef _WIN32
 WSADATA startup;if(WSAStartup(MAKEWORD(2,2),&startup)!=0)return SINAPIS_USB_IO;
#endif
 sinapis_vusb *v=(sinapis_vusb*)calloc(1,sizeof(*v));if(!v)return SINAPIS_USB_IO;
 v->socket=socket(AF_INET,SOCK_STREAM,0);if(v->socket==BAD_SOCKET){free(v);return SINAPIS_USB_IO;}
 /* Each synchronous USB transfer sends a short header before its payload.
  * Nagle plus delayed ACK otherwise inserts a TCP timer into every request. */
 int no_delay=1;
 if(setsockopt(v->socket,IPPROTO_TCP,TCP_NODELAY,(const char*)&no_delay,sizeof(no_delay))!=0){sinapis_vusb_close(v);return SINAPIS_USB_IO;}
#ifdef _WIN32
 u_long nonblock=1;ioctlsocket(v->socket,FIONBIO,&nonblock);
#else
 int flags=fcntl(v->socket,F_GETFL,0);if(flags<0||fcntl(v->socket,F_SETFL,flags|O_NONBLOCK)<0){sinapis_vusb_close(v);return SINAPIS_USB_IO;}
#endif
 struct sockaddr_in address;memset(&address,0,sizeof(address));address.sin_family=AF_INET;address.sin_port=htons((uint16_t)port);address.sin_addr.s_addr=htonl(0x7f000001);
 int connected=connect(v->socket,(struct sockaddr*)&address,sizeof(address));
 if(connected!=0){
#ifdef _WIN32
  if(WSAGetLastError()!=WSAEWOULDBLOCK){sinapis_vusb_close(v);return SINAPIS_USB_IO;}
#else
  if(errno!=EINPROGRESS){sinapis_vusb_close(v);return SINAPIS_USB_IO;}
#endif
  int error=ready(v,1,now_ms()+timeout_ms);if(error){sinapis_vusb_close(v);return error;}
  int socket_error=0;
#ifdef _WIN32
  int length=sizeof(socket_error);
#else
  socklen_t length=sizeof(socket_error);
#endif
  if(getsockopt(v->socket,SOL_SOCKET,SO_ERROR,(char*)&socket_error,&length)!=0||socket_error){sinapis_vusb_close(v);return SINAPIS_USB_IO;}
 }
 *out=v;return 0;
}
void sinapis_vusb_close(sinapis_vusb *v){if(!v)return;invalid(v,0);free(v);
#ifdef _WIN32
 WSACleanup();
#endif
}
int sinapis_vusb_reset(sinapis_vusb *v,unsigned timeout_ms){return request(v,0,2,NULL,0,NULL,0,4,timeout_ms);}
int sinapis_vusb_control(sinapis_vusb *v,uint8_t type,uint8_t command,uint16_t value,uint16_t index,unsigned char *data,uint16_t length,unsigned timeout_ms){
 unsigned char payload[MAX_FRAME];size_t out_length=(type&0x80)?0:length;
 if(out_length+8>MAX_PAYLOAD||length>MAX_PAYLOAD||(!data&&length))return SINAPIS_USB_INVALID;
 payload[0]=type;payload[1]=command;put16(payload+2,value);put16(payload+4,index);put16(payload+6,length);
 if(out_length)memcpy(payload+8,data,out_length);
 int count=request(v,0,1,payload,out_length+8,(type&0x80)?data:NULL,(type&0x80)?length:0,1,timeout_ms);
 return count<0?count:((type&0x80)?count:length);
}
int sinapis_vusb_bulk(sinapis_vusb *v,uint8_t endpoint,unsigned char *data,int length,int *transferred,unsigned timeout_ms){
 if(!v||!transferred||length<0||length>(int)MAX_PAYLOAD||!(endpoint&15)||(endpoint&0x70)||(!data&&length))return SINAPIS_USB_INVALID;
 *transferred=0;
 if(!(endpoint&0x80)){
  if(length>32768)return SINAPIS_USB_INVALID;
  int result=request(v,endpoint,1,data,(size_t)length,NULL,0,1,timeout_ms);if(result<0)return result;*transferred=length;return 0;
 }
 if(length==0)return 0;
 if(v->remainder_size&&v->remainder_ep!=endpoint)return SINAPIS_USB_INVALID;
 if(!v->remainder_size){int count=request(v,endpoint,1,NULL,0,v->remainder,sizeof(v->remainder),1,timeout_ms);if(count<0)return count;v->remainder_size=(size_t)count;v->remainder_ep=endpoint;}
 size_t count=v->remainder_size<(size_t)length?v->remainder_size:(size_t)length;
 memcpy(data,v->remainder,count);v->remainder_size-=count;memmove(v->remainder,v->remainder+count,v->remainder_size);*transferred=(int)count;return 0;
}
int sinapis_vusb_string(sinapis_vusb *v,uint8_t index,char *out,size_t capacity,unsigned timeout_ms){
 if(!out||!capacity)return SINAPIS_USB_INVALID;
 unsigned char descriptor[255];int count=sinapis_vusb_control(v,0x80,6,(uint16_t)(0x300|index),0x409,descriptor,sizeof(descriptor),timeout_ms);
 if(count<2||descriptor[1]!=3||descriptor[0]>count||(descriptor[0]&1))return SINAPIS_USB_INVALID;
 size_t written=0;for(size_t i=2;i<descriptor[0]&&written+1<capacity;i+=2){out[written++]=le16(descriptor+i)<128?(char)descriptor[i]:'?';}out[written]=0;return (int)written;
}
