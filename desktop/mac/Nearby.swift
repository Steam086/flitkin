import Foundation
import CoreBluetooth

// FKP1 prefix plus one or both IPv4 (7) and IPv6 (19) endpoints.
private let pairBeaconSize = (56 + 7)...(56 + 7 + 19)

private struct Payload: Decodable {
    let Service: UUID
    let Records: [String: Data]
    let ReplyID: UUID?
}

private let queue = DispatchQueue(label: "com.flitkin.nearby")
private var current: Beacon?

private final class Beacon: NSObject, CBPeripheralManagerDelegate {
    let payload: Payload
    var radio: CBPeripheralManager!
    var status: Int32 = 0
    var adding = false
    var replies = [Data]()

    init(_ value: Payload) {
        payload = value
        super.init()
        radio = CBPeripheralManager(delegate: self, queue: queue,
            options: [CBPeripheralManagerOptionShowPowerAlertKey: false])
    }

    func peripheralManagerDidUpdateState(_ peripheral: CBPeripheralManager) {
        switch peripheral.state {
        case .poweredOn:
            guard !adding else { return }
            adding = true
            let service = CBMutableService(type: CBUUID(nsuuid: payload.Service), primary: true)
            service.characteristics = payload.Records.compactMap { key, bytes in
                guard let uuid = UUID(uuidString: key), bytes.count <= 512 else { return nil }
                return CBMutableCharacteristic(type: CBUUID(nsuuid: uuid), properties: .read,
                                               value: bytes, permissions: .readable)
            }
            if let reply = payload.ReplyID {
                service.characteristics?.append(CBMutableCharacteristic(type: CBUUID(nsuuid: reply),
                    properties: .write, value: nil, permissions: .writeable))
            }
            peripheral.add(service)
        case .unknown, .resetting:
            adding = false
            status = 0
        case .unauthorized:
            adding = false
            status = -2
        default:
            adding = false
            status = -1
        }
    }

    func peripheralManager(_ peripheral: CBPeripheralManager, didAdd service: CBService, error: Error?) {
        guard peripheral.state == .poweredOn, adding else { return }
        guard error == nil else {
            adding = false
            status = -1
            return
        }
        peripheral.startAdvertising([CBAdvertisementDataServiceUUIDsKey: [service.uuid]])
    }

    func peripheralManagerDidStartAdvertising(_ peripheral: CBPeripheralManager, error: Error?) {
        guard peripheral.state == .poweredOn, adding else { return }
        if error != nil { adding = false }
        status = error == nil ? 1 : -1
    }

    func peripheralManager(_ peripheral: CBPeripheralManager, didReceiveWrite requests: [CBATTRequest]) {
        guard let request = requests.first else { return }
        guard requests.count == 1, request.offset == 0, let reply = payload.ReplyID,
              request.characteristic.uuid == CBUUID(nsuuid: reply),
              let bytes = request.value, bytes.count == 80, replies.count < 8 else {
            peripheral.respond(to: request, withResult: .requestNotSupported)
            return
        }
        replies.append(bytes)
        peripheral.respond(to: request, withResult: .success)
    }

    func stop() {
        radio.delegate = nil
        if radio.state == .poweredOn {
            radio.stopAdvertising()
            radio.removeAllServices()
        }
    }
}

@_cdecl("FlitKinNearbyAuthorized")
public func authorized() -> Int32 {
    // Only the sibling daemon may use this private pipe.
    var path = [CChar](repeating: 0, count: 4096)
    guard proc_pidpath(getppid(), &path, UInt32(path.count)) > 0,
          let executable = Bundle.main.executableURL,
          String(cString: path) == executable.deletingLastPathComponent()
            .appendingPathComponent("flitkind").resolvingSymlinksInPath().path else { return 0 }
    return CBManager.authorization == .allowedAlways ? 1 : 0
}

@_cdecl("FlitKinNearbyStart")
public func start(_ json: UnsafePointer<CChar>) -> Int32 {
    guard let data = String(validatingUTF8: json)?.data(using: .utf8),
          let payload = try? JSONDecoder().decode(Payload.self, from: data),
          !payload.Records.isEmpty else { return -1 }
    // Automatic reconnect broadcasts must not initiate a privacy prompt.
    if payload.ReplyID != nil && CBManager.authorization != .allowedAlways { return -2 }
    return queue.sync {
        current?.stop()
        current = Beacon(payload)
        return 0
    }
}

@_cdecl("FlitKinNearbyStatus")
public func status() -> Int32 {
    queue.sync { current?.status ?? -1 }
}

@_cdecl("FlitKinNearbyPop")
public func pop(_ buffer: UnsafeMutablePointer<UInt8>, _ capacity: Int32) -> Int32 {
    queue.sync {
        guard let beacon = current, let first = beacon.replies.first,
              first.count <= Int(capacity) else { return 0 }
        beacon.replies.removeFirst().copyBytes(to: buffer, count: first.count)
        return Int32(first.count)
    }
}

@_cdecl("FlitKinNearbyStop")
public func stop() {
    queue.sync {
        current?.stop()
        current = nil
    }
}

private var scanner: PairScanner?

private final class PairScanner: NSObject, CBCentralManagerDelegate, CBPeripheralDelegate {
    private struct PendingRead {
        let peripheral: CBPeripheral
        let service: CBUUID
        let attempt: Int
    }

    private struct CachedRecord {
        let data: Data
        let readAt: TimeInterval
    }

    let own: CBUUID?
    let field = CBUUID(string: "464b5001-0000-0000-0000-000000000001")
    let maxParallel = 4
    var central: CBCentralManager!
    private var pending = [UUID: PendingRead]()
    private var canceling = [UUID: CBPeripheral]()
    private var cancelGen = [UUID: Int]()
    var attempted = [CBUUID: TimeInterval]()
    private var records = [CBUUID: CachedRecord]()
    var attempts = 0
    var results = [Data]()
    var failed = false

    init(_ own: UUID?) {
        self.own = own.map { CBUUID(nsuuid: $0) }
        super.init()
        central = CBCentralManager(delegate: self, queue: queue,
            options: [CBCentralManagerOptionShowPowerAlertKey: false])
    }

    func centralManagerDidUpdateState(_ central: CBCentralManager) {
        if central.state == .poweredOn {
            // Each invitation has a unique service UUID. Match its prefix before connecting.
            central.scanForPeripherals(withServices: nil, options: [CBCentralManagerScanOptionAllowDuplicatesKey: true])
        } else {
            finishAll()
            canceling.removeAll()
            cancelGen.removeAll()
            failed = central.state == .unauthorized || central.state == .unsupported
        }
    }

    func centralManager(_ central: CBCentralManager, didDiscover peripheral: CBPeripheral,
                        advertisementData: [String: Any], rssi RSSI: NSNumber) {
        guard results.count < 16,
              let ids = advertisementData[CBAdvertisementDataServiceUUIDsKey] as? [CBUUID],
              let id = ids.first(where: { $0 != own && $0.data.count == 16 && $0.data.starts(with: [0x46, 0x4b, 0x50, 1]) })
              else { return }
        let now = ProcessInfo.processInfo.systemUptime
        if let last = attempted[id], now - last < 4 { return }
        if let cached = records[id] {
            if now - cached.readAt < 10 {
                attempted[id] = now
                results.append(cached.data)
                return
            }
            records.removeValue(forKey: id)
        }
        let peerID = peripheral.identifier
        guard pending[peerID] == nil,
              canceling[peerID] == nil,
              !pending.values.contains(where: { $0.service == id }),
              pending.count < maxParallel,
              attempts < 32 else { return }
        attempts += 1
        attempted[id] = now
        let attempt = attempts
        pending[peerID] = PendingRead(peripheral: peripheral, service: id, attempt: attempt)
        peripheral.delegate = self
        central.connect(peripheral)
        queue.asyncAfter(deadline: .now() + 5) { [weak self] in
            self?.finish(peerID, attempt: attempt)
        }
    }

    func centralManager(_ central: CBCentralManager, didConnect peripheral: CBPeripheral) {
        guard let item = pending[peripheral.identifier], item.peripheral === peripheral else { return }
        peripheral.discoverServices([item.service])
    }

    func centralManager(_ central: CBCentralManager, didFailToConnect peripheral: CBPeripheral, error: Error?) {
        let id = peripheral.identifier
        if canceling[id] === peripheral {
            canceling.removeValue(forKey: id)
            cancelGen.removeValue(forKey: id)
        }
        if let item = pending[id], item.peripheral === peripheral { finish(id, attempt: item.attempt) }
    }

    func centralManager(_ central: CBCentralManager, didDisconnectPeripheral peripheral: CBPeripheral, error: Error?) {
        let id = peripheral.identifier
        if canceling[id] === peripheral {
            canceling.removeValue(forKey: id)
            cancelGen.removeValue(forKey: id)
        }
        if let item = pending[id], item.peripheral === peripheral { finish(id, attempt: item.attempt) }
    }

    func peripheral(_ peripheral: CBPeripheral, didDiscoverServices error: Error?) {
        guard let item = pending[peripheral.identifier], item.peripheral === peripheral else { return }
        guard error == nil, let match = peripheral.services?.first(where: { $0.uuid == item.service }) else {
            finish(peripheral.identifier, attempt: item.attempt)
            return
        }
        peripheral.discoverCharacteristics([field], for: match)
    }

    func peripheral(_ peripheral: CBPeripheral, didDiscoverCharacteristicsFor found: CBService, error: Error?) {
        guard let item = pending[peripheral.identifier], item.peripheral === peripheral, found.uuid == item.service else { return }
        guard error == nil, let value = found.characteristics?.first(where: { $0.uuid == field && $0.properties.contains(.read) }) else {
            finish(peripheral.identifier, attempt: item.attempt)
            return
        }
        peripheral.readValue(for: value)
    }

    func peripheral(_ peripheral: CBPeripheral, didUpdateValueFor value: CBCharacteristic, error: Error?) {
        guard let item = pending[peripheral.identifier], item.peripheral === peripheral,
              value.service?.uuid == item.service, value.uuid == field else { return }
        defer { finish(peripheral.identifier, attempt: item.attempt) }
        if error == nil, let bytes = value.value, pairBeaconSize.contains(bytes.count) {
            let data = item.service.data + bytes
            records[item.service] = CachedRecord(data: data, readAt: ProcessInfo.processInfo.systemUptime)
            results.append(data)
        }
    }

    func finish(_ id: UUID, attempt: Int? = nil) {
        guard let item = pending[id], attempt == nil || item.attempt == attempt else { return }
        pending.removeValue(forKey: id)
        item.peripheral.delegate = nil
        if central.state == .poweredOn && item.peripheral.state != .disconnected {
            canceling[id] = item.peripheral
            let gen = item.attempt
            cancelGen[id] = gen
            central.cancelPeripheralConnection(item.peripheral)
            queue.asyncAfter(deadline: .now() + 2) { [weak self] in
                guard let self, self.cancelGen[id] == gen else { return }
                self.canceling.removeValue(forKey: id)
                self.cancelGen.removeValue(forKey: id)
            }
        }
    }

    func finishAll() {
        for id in Array(pending.keys) { finish(id) }
    }

    func stop() {
        central.delegate = nil
        if central.isScanning { central.stopScan() }
        finishAll()
        canceling.removeAll()
        cancelGen.removeAll()
    }
}

@_cdecl("FlitKinScanStart")
public func scanStart(_ own: UnsafePointer<CChar>) -> Int32 {
    let text = String(cString: own)
    let id: UUID?
    if text.isEmpty {
        id = nil
    } else if let parsed = UUID(uuidString: text) {
        id = parsed
    } else {
        return -1
    }
    return queue.sync {
        scanner?.stop()
        scanner = PairScanner(id)
        return 0
    }
}

@_cdecl("FlitKinScanNext")
public func scanNext(_ buffer: UnsafeMutablePointer<UInt8>, _ capacity: Int32) -> Int32 {
    queue.sync {
        guard let scanner, !scanner.failed else { return -1 }
        guard let first = scanner.results.first, first.count <= Int(capacity) else { return 0 }
        scanner.results.removeFirst().copyBytes(to: buffer, count: first.count)
        return Int32(first.count)
    }
}

@_cdecl("FlitKinScanStop")
public func scanStop() {
    queue.sync {
        scanner?.stop()
        scanner = nil
    }
}

// A permission check must never start discovery or publish an invitation.
private final class PermissionProbe: NSObject, CBCentralManagerDelegate {
    var central: CBCentralManager!
    var state: CBManagerState = .unknown

    override init() {
        super.init()
        central = CBCentralManager(delegate: self, queue: queue,
            options: [CBCentralManagerOptionShowPowerAlertKey: false])
    }

    func centralManagerDidUpdateState(_ central: CBCentralManager) {
        state = central.state
    }
}

private var probe: PermissionProbe?

@_cdecl("FlitKinBluetoothPermission")
public func bluetoothPermission(_ mode: Int32) -> Int32 {
    queue.sync {
        if mode == -1 {
            probe?.central.delegate = nil
            probe = nil
            return 0
        }
        switch CBManager.authorization {
        case .denied: return 2
        case .restricted: return 3
        case .notDetermined:
            if mode != 1 { return 1 }
        case .allowedAlways: break
        @unknown default: return -1
        }
        if probe == nil { probe = PermissionProbe() }
        switch probe?.state {
        case .poweredOn: return 4
        case .poweredOff: return 5
        case .unsupported: return 6
        default: return 0
        }
    }
}
