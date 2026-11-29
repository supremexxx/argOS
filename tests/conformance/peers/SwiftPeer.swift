import Foundation
import zlib

enum CodecError: Error { case invalidData, limitExceeded }

// Window bits 15 + 16 select gzip framing, including its CRC and length trailer.
func gzip(_ input: Data, encode: Bool) throws -> Data {
    var stream = z_stream()
    let size = Int32(MemoryLayout<z_stream>.size)
    let initCode = encode
        ? deflateInit2_(&stream, Z_DEFAULT_COMPRESSION, Z_DEFLATED, 31, 8, Z_DEFAULT_STRATEGY, zlibVersion(), size)
        : inflateInit2_(&stream, 31, zlibVersion(), size)
    guard initCode == Z_OK else { throw CodecError.invalidData }
    defer {
        if encode { deflateEnd(&stream) } else { inflateEnd(&stream) }
    }
    return try input.withUnsafeBytes { (bytes: UnsafeRawBufferPointer) in
        stream.next_in = UnsafeMutablePointer(mutating: bytes.bindMemory(to: UInt8.self).baseAddress)
        stream.avail_in = uInt(bytes.count)
        var output = Data()
        var chunk = [UInt8](repeating: 0, count: 16 * 1024)
        while true {
            let status = chunk.withUnsafeMutableBufferPointer { buffer in
                stream.next_out = buffer.baseAddress
                stream.avail_out = uInt(buffer.count)
                return encode ? deflate(&stream, Z_FINISH) : inflate(&stream, Z_NO_FLUSH)
            }
            let produced = chunk.count - Int(stream.avail_out)
            let limit = 5 * 1024 * 1024 + (encode ? 64 * 1024 : 0)
            guard output.count + produced <= limit else { throw CodecError.limitExceeded }
            output.append(contentsOf: chunk.prefix(produced))
            if status == Z_STREAM_END {
                if stream.avail_in == 0 { return output }
                guard !encode, inflateReset2(&stream, 31) == Z_OK else { throw CodecError.invalidData }
            } else if status != Z_OK {
                throw CodecError.invalidData
            }
        }
    }
}

do {
    let bytes = FileHandle.standardInput.readDataToEndOfFile()
    let json = CommandLine.arguments[1] == "gzip" ? try gzip(bytes, encode: false) : bytes
    let envelope = try JSONSerialization.jsonObject(with: json)
    let encoded = try JSONSerialization.data(withJSONObject: envelope, options: [.sortedKeys])
    let output = CommandLine.arguments[2] == "gzip" ? try gzip(encoded, encode: true) : encoded
    FileHandle.standardOutput.write(output)
} catch {
    FileHandle.standardError.write(Data("invalid fixture\n".utf8))
    exit(1)
}
