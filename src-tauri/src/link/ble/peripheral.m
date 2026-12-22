#import <CoreBluetooth/CoreBluetooth.h>

static CBUUID *uuid(int i) {
    return [CBUUID UUIDWithString:[NSString stringWithFormat:@"d47a000%d-6258-483d-9e1c-809e9fc00113",i]];
}
@interface DTPeripheral : NSObject<CBPeripheralManagerDelegate>
@property(strong) dispatch_queue_t queue;
@property(strong) CBPeripheralManager *manager;
@property(strong) CBMutableCharacteristic *tx;
@property(strong) CBCentral *peer;
@property(strong) NSMutableArray<NSData *> *packets;
@property int state;
@property BOOL blocked;
@end
@implementation DTPeripheral
- (void)peripheralManagerDidUpdateState:(CBPeripheralManager *)m {
    if (m.state != CBManagerStatePoweredOn) {
        self.state = m.state == CBManagerStateUnauthorized ? -2 : -1;
        return;
    }
    if (self.state < 0) return;
    CBMutableService *service=[[CBMutableService alloc] initWithType:uuid(0) primary:YES];
    CBMutableCharacteristic *info=[[CBMutableCharacteristic alloc] initWithType:uuid(1)
        properties:CBCharacteristicPropertyRead value:[@"DaTap/1" dataUsingEncoding:NSUTF8StringEncoding]
        permissions:CBAttributePermissionsReadable];
    self.tx=[[CBMutableCharacteristic alloc] initWithType:uuid(2) properties:CBCharacteristicPropertyNotify value:nil permissions:0];
    CBMutableCharacteristic *rx=[[CBMutableCharacteristic alloc] initWithType:uuid(3)
        properties:CBCharacteristicPropertyWrite|CBCharacteristicPropertyWriteWithoutResponse
        value:nil permissions:CBAttributePermissionsWriteable];
    service.characteristics=@[info,self.tx,rx];
    [m addService:service];
}
- (void)peripheralManager:(CBPeripheralManager *)m didAddService:(CBService *)s error:(NSError *)error {
    if(error){ self.state=-3; return; }
    [m startAdvertising:@{CBAdvertisementDataServiceUUIDsKey:@[uuid(0)]}];
}
- (void)peripheralManagerDidStartAdvertising:(CBPeripheralManager *)m error:(NSError *)error {
    if(error) self.state=-3;
    else if(!self.state) self.state=1;
}
- (void)peripheralManager:(CBPeripheralManager *)m central:(CBCentral *)c didSubscribeToCharacteristic:(CBCharacteristic *)ch {
    if(self.peer || self.state<0 || ch!=self.tx) return;
    self.peer=c;
    [m stopAdvertising];
    self.state=(int)MIN(512,c.maximumUpdateValueLength);
}
- (void)peripheralManager:(CBPeripheralManager *)m central:(CBCentral *)c didUnsubscribeFromCharacteristic:(CBCharacteristic *)ch {
    if([c.identifier isEqual:self.peer.identifier]) self.state=-4;
}
- (void)peripheralManagerIsReadyToUpdateSubscribers:(CBPeripheralManager *)m {self.blocked=NO;}
- (void)peripheralManager:(CBPeripheralManager *)m didReceiveWriteRequests:(NSArray<CBATTRequest *> *)requests {
    for(CBATTRequest *r in requests) {
        if(![r.central.identifier isEqual:self.peer.identifier] || r.offset || ![r.characteristic.UUID isEqual:uuid(3)] ||
           !r.value.length || r.value.length>512 || self.state<0 || self.packets.count>=256) {
            if([r.central.identifier isEqual:self.peer.identifier]) self.state=-5;
            [m respondToRequest:requests.firstObject withResult:CBATTErrorWriteNotPermitted]; return;
        }
        [self.packets addObject:[r.value copy]];
    }
    [m respondToRequest:requests.firstObject withResult:CBATTErrorSuccess];
}
@end

void *dt_start(void) {
    @autoreleasepool {
        DTPeripheral *p=[DTPeripheral new];
        p.queue=dispatch_queue_create("app.datap.gatt",DISPATCH_QUEUE_SERIAL);
        p.packets=[NSMutableArray array];
        dispatch_sync(p.queue,^{p.manager=[[CBPeripheralManager alloc] initWithDelegate:p queue:p.queue];});
        return (__bridge_retained void *)p;
    }
}
void dt_stop(void *ptr) {
    @autoreleasepool {
        DTPeripheral *p=(__bridge_transfer DTPeripheral *)ptr;
        dispatch_sync(p.queue,^{
            p.manager.delegate=nil;
            if(p.manager.state==CBManagerStatePoweredOn){
                [p.manager stopAdvertising]; [p.manager removeAllServices];
            }
            p.manager=nil;
        });
    }
}
int dt_poll(void *ptr, unsigned char *buf,int *len) {
    DTPeripheral *p=(__bridge DTPeripheral *)ptr;
    __block int state;
    dispatch_sync(p.queue,^{ @autoreleasepool {
        state=p.state;
        NSData *data=p.packets.firstObject;
        if(data){ *len=(int)data.length; [data getBytes:buf length:data.length]; [p.packets removeObjectAtIndex:0]; }
    }});
    return state;
}
bool dt_write(void *ptr,const unsigned char *bytes,int len) {
    DTPeripheral *p=(__bridge DTPeripheral *)ptr;
    __block bool sent=false;
    dispatch_sync(p.queue,^{ @autoreleasepool {
        if(!p.blocked && p.state>=20) {
            sent=[p.manager updateValue:[NSData dataWithBytes:bytes length:len] forCharacteristic:p.tx onSubscribedCentrals:@[p.peer]];
            p.blocked=!sent;
        }
    }});
    return sent;
}
