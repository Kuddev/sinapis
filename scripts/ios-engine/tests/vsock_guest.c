/* Authored synthetic guest for Sinapis virtqueue protocol tests. SPDX-License-Identifier: MIT */
typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
typedef unsigned long long u64;
#define QUEUE 256
#define WRITE 2

struct desc { u64 address; u32 length; u16 flags, next; };
struct avail { u16 flags, index, ring[QUEUE], event; };
struct used { u16 flags, index; struct { u32 id, length; } ring[QUEUE]; u16 event; };
struct header { u64 src, dst; u32 sport, dport, length; u16 type, op; u32 flags, allocation, forwarded; } __attribute__((packed));
struct packet { struct header header; u8 payload[65536]; };
static volatile struct desc descriptors[3][QUEUE] __attribute__((aligned(4096)));
static volatile struct avail available[3] __attribute__((aligned(4096)));
static volatile struct used consumed[3] __attribute__((aligned(4096)));
static struct packet tx;
static volatile u8 incoming[2][48] __attribute__((aligned(16)));
static volatile u32 *mmio;

void *memset(void *destination, int value, unsigned long length) {
    u8 *d=destination;for(unsigned long i=0;i<length;i++)d[i]=(u8)value;return destination;
}
void *memcpy(void *destination,const void *source,unsigned long length) {
    u8 *d=destination;const u8 *s=source;for(unsigned long i=0;i<length;i++)d[i]=s[i];return destination;
}

static void barrier(void) { __asm__ volatile("dmb sy" ::: "memory"); }
static u32 read_reg(u32 offset) { return mmio[offset / 4]; }
static void write_reg(u32 offset, u32 value) { mmio[offset / 4] = value; barrier(); }
static u64 ticks(void) { u64 value; __asm__ volatile("mrs %0, cntvct_el0" : "=r"(value)); return value; }
static u64 frequency(void) { u64 value; __asm__ volatile("mrs %0, cntfrq_el0" : "=r"(value)); return value; }
static void text(const char *value) {
    volatile u32 *uart = (volatile u32 *)0x09000000;
    while (*value) { while (uart[6] & 32) {} uart[0] = *value++; }
}
static void exit_guest(u64 status) {
    u64 result[2] = {0x20026, status};
    register u64 x0 __asm__("x0") = 0x20;
    register u64 x1 __asm__("x1") = (u64)result;
    __asm__ volatile("hlt #0xf000" : "+r"(x0) : "r"(x1) : "memory");
    for (;;) {}
}
static void require(int condition, const char *failure) {
    if (!condition) { text(failure); exit_guest(1); }
}
static void wait_index(unsigned q, u16 expected) {
    u64 end = ticks() + frequency() * 10;
    while (consumed[q].index != expected && ticks() < end) { barrier(); }
    require(consumed[q].index == expected, "FAIL queue completion\n");
}
static void queue(unsigned number) {
    write_reg(0x30, number);
    /* This QEMU MMIO transport reports its generic maximum, not the device's
       initial queue size. Exercise all three queues with exactly 256 entries. */
    require(read_reg(0x34) >= QUEUE, "FAIL queue capacity\n");
    write_reg(0x38, QUEUE);
    write_reg(0x80, (u32)(u64)descriptors[number]); write_reg(0x84, 0);
    write_reg(0x90, (u32)(u64)&available[number]); write_reg(0x94, 0);
    write_reg(0xa0, (u32)(u64)&consumed[number]); write_reg(0xa4, 0);
    write_reg(0x44, 1);
}

void test_main(void) {
    for (unsigned i=0; i<32; i++) {
        volatile u32 *candidate=(volatile u32 *)(0x0a000000ULL+i*0x200);
        if (candidate[0]==0x74726976 && candidate[2]==19) {mmio=candidate;break;}
    }
    require(mmio!=0,"FAIL vsock not found\n");
    require(read_reg(4)==2,"FAIL modern transport\n");
    require(read_reg(0x100)==3 && read_reg(0x104)==0,"FAIL guest CID\n");
    write_reg(0x70,3);
    write_reg(0x14,1);require(read_reg(0x10)&1,"FAIL VERSION_1\n");
    write_reg(0x24,1);write_reg(0x20,1);
    write_reg(0x24,0);write_reg(0x20,0);
    write_reg(0x70,11);require(read_reg(0x70)&8,"FAIL features\n");
    for(unsigned q=0;q<3;q++)queue(q);
    write_reg(0x30,3);require(read_reg(0x34)==0,"FAIL extra queue\n");
    for(unsigned i=0;i<2;i++){
        descriptors[0][i].address=(u64)incoming[i];descriptors[0][i].length=48;descriptors[0][i].flags=WRITE;
        available[0].ring[i]=i;
    }
    available[0].index=2;
    tx.header=(struct header){.src=3,.dst=2,.sport=1339,.dport=50000,.length=4,.type=1,.op=5,.allocation=1<<20};
    tx.payload[0]='P';tx.payload[1]='I';tx.payload[2]='N';tx.payload[3]='G';
    descriptors[1][0]=(struct desc){(u64)&tx,48,0,0};available[1].ring[0]=0;available[1].index=1;
    barrier();write_reg(0x70,15);write_reg(0x50,0);write_reg(0x50,1);
    text("CONFIG_OK\n");wait_index(1,1);wait_index(0,2);
    require(consumed[0].ring[0].length==48&&consumed[0].ring[1].length==48,"FAIL split RX length\n");
    require(incoming[0][44]=='R'&&incoming[0][47]=='P'&&incoming[1][44]=='1'&&incoming[1][47]=='4',"FAIL split RX data\n");
    text("RX_OK\n");
    tx.header.length=65536;
    for(unsigned i=0;i<65536;i++)tx.payload[i]=(u8)i;
    for(unsigned i=0;i<QUEUE;i++){
        descriptors[1][i]=(struct desc){(u64)&tx,sizeof(tx),0,0};available[1].ring[(i+1)%QUEUE]=i;
    }
    barrier();available[1].index=QUEUE+1;barrier();write_reg(0x50,1);
    u64 end=ticks()+frequency()/5;while(ticks()<end){barrier();}
    require(consumed[1].index<QUEUE+1,"FAIL missing backpressure\n");
    text("BACKPRESSURE_OK\n");wait_index(1,QUEUE+1);text("TX_OK\n");
    tx.header.length=65537;
    descriptors[1][0]=(struct desc){(u64)&tx,44,0,0};available[1].ring[(QUEUE+1)%QUEUE]=0;
    barrier();available[1].index=QUEUE+2;barrier();write_reg(0x50,1);
    end=ticks()+frequency();while(!(read_reg(0x70)&64)&&ticks()<end){}
    require(read_reg(0x70)&64,"FAIL malformed TX not rejected\n");
    text("MALFORMED_OK\n");write_reg(0x70,0);require(read_reg(0x70)==0,"FAIL reset\n");
    text("RESET_OK\n");exit_guest(0);
}
