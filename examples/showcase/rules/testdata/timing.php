<?php
declare(strict_types=1);

// Native PHP benchmark only. Inputs are data. Neither the callable nor
// the path to a script can come from a JSON value.
function go_zone_fee(string $zone): int
{
    return ['local' => 800, 'remote' => 1500][$zone] ?? 0;
}

if (PHP_VERSION_ID < 80500 || PHP_VERSION_ID >= 80600 || PHP_INT_SIZE !== 8 || PHP_SAPI !== 'cli') {
    throw new RuntimeException('Requires PHP 8.5 CLI, 64-bit');
}
$name = $argv[1] ?? '';
if (!in_array($name, ['ranking', 'stream', 'review', 'freight', 'build', 'stock'], true)) {
    throw new InvalidArgumentException('Unknown rule');
}
$cases = json_decode(stream_get_contents(STDIN), true, 64, JSON_THROW_ON_ERROR);
if (count($cases) !== 3) throw new RuntimeException('Requires three presets');
$input = [$name, $cases[0]['input']];
if ((require 'dispatch.php') !== $cases[0]['output']) {
    throw new RuntimeException('Dispatch mismatch');
}
$args = array_column($cases, 'input');
$sizes = [];
foreach ($cases as $i => $case) {
    if ($name($args[$i]) !== $case['output']) throw new RuntimeException('Warm-up mismatch');
    $sizes[] = count($case['output']);
}

$check = ($argv[2] ?? '') === '--check';
$n = $check ? 3 : 9000;
for ($round = 0; $round < 2; ++$round) {
    $start = hrtime(true);
    for ($i = 0; $i < $n; ++$i) {
        $j = $i % 3;
        $x = $name($args[$j]);
        if (!is_array($x) || count($x) !== $sizes[$j]) throw new RuntimeException('Shape mismatch');
    }
    $elapsed = hrtime(true) - $start;
    if ($round === 0 && !$check) {
        $n = 3 * max(3000, min(3000000, (int)ceil(420000000 * $n / (3 * max(1, $elapsed)))));
    }
}
foreach ($cases as $i => $case) {
    if ($name($args[$i]) !== $case['output']) throw new RuntimeException('Result mismatch');
}
printf("PHP %s cli int=%d\n", PHP_VERSION, PHP_INT_SIZE);
printf("%s n=%d %.1f ns/op\n", $name, $n, $elapsed / $n);
$status = function_exists('opcache_get_status') ? opcache_get_status(false) : false;
$jit = $status['jit'] ?? [];
printf("runtime opcache=%d cached_scripts=%d jit_enabled=%d jit_on=%d jit_kind=%d jit_buffer=%d\n",
    (int)($status['opcache_enabled'] ?? false),
    (int)($status['opcache_statistics']['num_cached_scripts'] ?? 0),
    (int)($jit['enabled'] ?? false), (int)($jit['on'] ?? false),
    (int)($jit['kind'] ?? -1), (int)($jit['buffer_size'] ?? 0));
