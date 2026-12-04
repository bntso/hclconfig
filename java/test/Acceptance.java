import io.github.casterzip.hclconfig.HclConfig;
import io.github.casterzip.hclconfig.HclConfig.Format;
import java.io.IOException;
import java.io.StringReader;
import java.nio.file.Path;
import java.util.Locale;
import java.util.Map;
import java.util.Properties;

public class Acceptance {
    public static void main(String[] args) throws IOException {
        Path file = Path.of(args[0]);
        var options = new HclConfig.Options(args.length > 1 ? Path.of(args[1]) : null,
                args.length > 1 ? "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" : null);
        long start = System.nanoTime();
        String json = args.length > 1 ? HclConfig.read(file, Format.JSON, options) : HclConfig.read(file);
        System.out.printf(Locale.ROOT, "read_ms=%.2f%n", (System.nanoTime() - start) / 1e6);
        if (!json.contains("\"message\": \"001-example\"") || !json.contains("18446744073709551617"))
            throw new AssertionError("Unexpected JSON output");
        String yaml = HclConfig.read(file, Format.YAML, options);
        if (!yaml.contains("\"message\": \"001-example\"") || !yaml.contains("18446744073709551617"))
            throw new AssertionError("Unexpected YAML output");

        String text = args.length > 1 ? HclConfig.read(file, Format.PROPERTIES, options)
                : HclConfig.read(file, Format.PROPERTIES);
        var properties = new Properties();
        properties.load(new StringReader(text));
        var expected = Map.ofEntries(
                Map.entry("message", "001-example"),
                Map.entry("big", "18446744073709551617"),
                Map.entry("secret", "fixture-secret"),
                Map.entry("enabled", "true"),
                Map.entry("nothing", "null"),
                Map.entry("empty", "[]"),
                Map.entry("object", "{}"),
                Map.entry("ordinary[0].value", "null"),
                Map.entry("job[0].enabled", "true"),
                Map.entry("job[1].enabled", "false"),
                Map.entry("service.$unlabeled[0].code", "unlabeled"),
                Map.entry("service.api[0].code", "001"),
                Map.entry("service.api[1].code", "003"),
                Map.entry("service.api.code", "001"),
                Map.entry("service.api[0].endpoint.public.https[0].port", "443"),
                Map.entry("service.api.endpoint.public.https.port", "443"),
                Map.entry("service.api[1].endpoint.public.https.port", "8443"),
                Map.entry("service[\"label.with [punctuation]\"].code", "punctuation"),
                Map.entry("service[\"\"].code", "empty label"),
                Map.entry("service.$$unlabeled.code", "literal dollar"),
                Map.entry("route.api.$blocks.port", "80"),
                Map.entry("route.api.v1.port", "81"),
                Map.entry("route.api.$$blocks.port", "82"),
                Map.entry("keys[\"\"]", "empty"),
                Map.entry("keys[\"a.b\"]", "dotted"),
                Map.entry("keys.a.b", "nested"),
                Map.entry("keys.x:y=z", "separators"),
                Map.entry("keys.#note", "comment"),
                Map.entry("escaped", "  café 🚀\\path\nline\tend\r"));
        for (var entry : expected.entrySet()) {
            if (!entry.getValue().equals(properties.getProperty(entry.getKey())))
                throw new AssertionError("Unexpected property " + entry.getKey());
        }
        for (String key : new String[] {"ordinary.value", "job.enabled", "service.$unlabeled.code"}) {
            if (properties.containsKey(key))
                throw new AssertionError("Unexpected alias " + key);
        }
    }
}
