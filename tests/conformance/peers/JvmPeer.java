import com.google.gson.JsonElement;
import com.google.gson.JsonParser;
import java.io.*;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.zip.GZIPInputStream;
import java.util.zip.GZIPOutputStream;

/** Desktop JVM harness for the JSON and gzip primitives available to Android. */
public final class JvmPeer {
    public static void main(String[] args) throws Exception {
        int limit = 5 * 1024 * 1024;
        byte[] bytes;
        try (InputStream input = args[0].equals("gzip") ? new GZIPInputStream(System.in) : System.in) {
            bytes = input.readNBytes(limit + 1);
        }
        if (bytes.length > limit) throw new IOException("fixture too large");
        String json = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes)).toString();
        JsonElement envelope = JsonParser.parseString(json);
        try (OutputStream output = args[1].equals("gzip") ? new GZIPOutputStream(System.out) : System.out) {
            output.write(envelope.toString().getBytes(StandardCharsets.UTF_8));
        }
    }
}
