<?php
declare(strict_types=1);

// For a trusted CLI with -n. Model the same calls as the Go benchmarks.
// The argument selects one fixed suite. It is never used as a file path.
$group = $argv[1] ?? 'language';
if ($argc > 3 || ($argc === 3 && $argv[2] !== '--check')) {
    throw new InvalidArgumentException('Expected a group and optional --check');
}
switch ($group) {
    case 'language':
        require __DIR__ . '/workloads.php';
        $cases = [
            ['sum10000', null, 49995000, 8000],
            ['sort256', null, 636, 35000],
            ['stream256', null, 384, 20000],
        ];
        break;
    case 'extended':
        require __DIR__ . '/extended.php';
        $items = [];
        for ($i = 0; $i < 1024; ++$i) {
            $items[] = ($i * 619 + 17) % 1024;
        }
        $cases = [
            ['rangeSum', 8191, 33550194, 6000],
            ['transformSum', 4096, 2039268, 3000],
            ['totalItems', $items, 524799, 18000],
            ['orderedItems', $items, 1534, 1800],
            ['mapItems', $items, 283, 1400],
            ['totalStream', 1024, 1575424, 3000],
            ['bills', $items, 2096128, 4000],
            ['branchSum', $items, 173889, 8000],
            ['labels', 100, 690, 20000],
            ['price', 17, 53, 3000000],
        ];
        break;
    case 'general':
        require __DIR__ . '/general.php';
        $items = $rows = [];
        for ($i = 0; $i < 128; ++$i) {
            $items[] = ($i * 619 + 17) % 1024;
            $rows[] = ['active' => $i % 4 != 0, 'unit' => ($i * 13) % 379, 'qty' => $i % 7 + 1];
        }
        $cases = [
            ['fibonacci', 16, 987, 1600],
            ['invoice', $rows, 67907, 36000],
            ['smoothing', $items, 55801, 60000],
            ['lookupScore', $items, 523, 70000],
            ['groupSort', $items, 1017, 2500],
            ['bitScore', $items, 48768, 85000],
        ];
        break;
    case 'representative':
        require __DIR__ . '/representative.php';
        $rows = [];
        $names = ['north', 'west', 'south', 'east'];
        for ($i = 0; $i < 64; ++$i) {
            $rows[] = [
                'group' => $names[$i % 4],
                'price' => ($i * 53 + 7) % 119,
                'qty' => ($i % 5) + 1,
                'active' => $i % 7 != 3,
            ];
        }
        $cases = [
            ['groupedTotals', $rows, -405, 45000],
            ['applyPolicy', $rows, 1462, 12000],
            ['rankedRows', $rows, 196, 5000],
            ['textReport', $rows, 781, 22000],
        ];
        break;
    case 'validation':
        require __DIR__ . '/validation.php';
        $values = $regions = $packages = [];
        for ($i = 0; $i < 96; ++$i) {
            $v = ($i * 73 + 11) % 251;
            $values[] = $v;
            $regions[] = $v % 19;
            $packages[] = ['cm' => $v % 23, 'mass' => 3 + $i * 17 % 41, 'id' => $i, 'paid' => $i % 7 < 4];
        }
        $cases = [
            ['tierCharge', 379, 1258, 1800000],
            ['adjustBins', $values, 388, 32000],
            ['regionCounts', $regions, 1964, 34000],
            ['peakWindow', $values, 954, 29000],
            ['sortParcels', $packages, 635312, 2100],
            ['dispatchCost', $packages, 1496, 13000],
        ];
        break;
    case 'mixed':
        require __DIR__ . '/mixed.php';
        $weights = [97, 549, 950, 1407];
        $entries = $orders = [];
        $codes = ['tea','red','ink','rice','nut','oil','pen'];
        for ($seed = 0; $seed < 4; ++$seed) {
            $numbers = $rows = [];
            for ($j = 0; $j < 128; ++$j) {
                $numbers[] = ($j * 47 + $seed * 17 + 3) % 101 - 50;
            }
            for ($j = 0; $j < 48; ++$j) {
                $net = ($j * 31 + $seed * 13) % 99 + 1;
                $spec = ['base' => $net + 5];
                if (($j + $seed) % 3 === 0) $spec['rebate'] = 4;
                $rows[] = ['code' => $codes[($j * 11 + $seed) % 7], 'id' => $j,
                           'live' => ($j + $seed) % 5 !== 0, 'net' => $net,
                           'qty' => ($j + $seed * 3) % 8 + 1, 'spec' => $spec];
            }
            $entries[] = $numbers;
            $orders[] = $rows;
        }
        $cases = [
            ['postage', $weights, [59,944,1746,3117], 1400000],
            ['stockRange', $entries, [6377,6332,6385,6341], 22000],
            ['dayPrices', $entries, [352,321,-13,562], 24000],
            ['cashTrace', $entries, [129472,126505,122831,130469], 9200],
            ['orderValue', $orders, [9462,9006,9108,9938], 28000],
            ['stockTags', $orders, [294,295,295,295], 16000],
            ['sortLabels', $orders, [394700,441005,810,50615], 3000],
            ['partialBasket', $orders, [2373,2567,2250,2253], 34000],
        ];
        break;
    case 'transfer':
        require __DIR__ . '/../benchmarks/transfer/transfer.php';
        $inputs = [];
        for ($seed = 0; $seed < 4; ++$seed) $inputs[] = transferInputs($seed);
        $changes = array_column($inputs, 0);
        $bins = array_column($inputs, 1);
        $cases = [
            ['balances', $changes, [789051,654290,520000,399005], 8200],
            ['pickBins', $bins, [290106,160829,30704,263039], 4100],
            ['bookTotals', $changes, [5970502,5120375,4050613,5860580], 30000],
            ['adjustFees', $changes, [4935,1908,723,0], 9200],
            ['effectiveAccess', $bins, [830,790,830,830], 18000],
            ['replaceOutliers', $changes, [-492,317,-44,-78], 11200],
            ['checkOrder', $changes, [-4295,-2077,11753,-1576], 27000],
            ['firstPage', $bins, [184,160,184,192], 30000],
        ];
        break;
    case 'scenarios':
        require __DIR__ . '/../benchmarks/transfer/scenarios.php';
        $rows = [];
        for ($seed = 0; $seed < 4; ++$seed) $rows[] = scenarioRows($seed);
        $cases = [
            ['billBatch', $rows, [8246,9953,10159,7635], 26000],
            ['coveredMinutes', $rows, [164,166,172,152], 9500],
            ['teamBacklog', $rows, [306,464,325,425], 26000],
            ['dispatchWindow', $rows, [208,2069,5635,6089], 32000],
            ['receiptBytes', $rows, [130,130,138,137], 23000],
        ];
        break;
    case 'builtins':
        if (PHP_VERSION_ID < 80500 || PHP_VERSION_ID >= 80600 || PHP_INT_SIZE !== 8 || PHP_SAPI !== 'cli') {
            throw new RuntimeException('Requires PHP 8.5 CLI, 64-bit');
        }
        require __DIR__ . '/builtins.php';
        [$ints, $fields, $paths, $rows] = batch_inputs();
        $export = $invoice = [];
        $normalized = ['aa.bb.cc', 'north.1', 'a...b', 'text'];
        for ($i = 0; $i < 128; $i++) {
            $export[] = str_pad((string)($i + 1), 3, '0', STR_PAD_LEFT).':'.$normalized[$i % 4];
            if ($i % 2 === 1) {
                $invoice[] = '{"id":'.($i % 80).',"price":"'.intdiv($i * 11, 100).'.'
                    .str_pad((string)($i * 11 % 100), 2, '0', STR_PAD_LEFT).'","qty":'.($i + 1).'}';
            }
        }
        $cases = [
            ['batch_map', $ints, 24512, 40000],
            ['batch_reduce', $ints, 8128, 40000],
            ['batch_filters', $ints, 4096, 40000],
            ['batch_sum', $ints, 8128, 350000],
            ['batch_range', $ints, 3040, 180000],
            ['batch_fields', $fields, 544, 30000],
            ['batch_labels', $ints, 1954, 3000],
            ['batch_text', $paths, 768, 8000],
            ['batch_columns', $rows, 76921, 60000],
            ['batch_export', $paths, implode("\n", $export), 3000],
            ['batch_invoice', $rows, '['.implode(',', $invoice).']', 3000],
        ];
        break;
    default:
        throw new InvalidArgumentException('Unknown benchmark suite');
}

echo 'PHP ', PHP_VERSION, ' ', PHP_SAPI,
     ' opcache_cli=', (int)ini_get('opcache.enable_cli'),
     ' jit=', ini_get('opcache.jit'), PHP_EOL;

// Dispatch on the argument shape only once per round, outside the timed
// loop. Round zero is always an untimed warm-up with the same checks.
$rounds = $argc === 3 ? 0 : 5;
foreach ($cases as [$name, $arg, $expected, $iterations]) {
    for ($round = 0; $round <= $rounds; ++$round) {
        $n = $round === 0 ? 100 : $iterations;
        if ($arg === null) {
            $start = hrtime(true);
            for ($i = 0; $i < $n; ++$i) {
                if ($name() !== $expected) throw new Exception('Wrong result for '.$name);
            }
        } elseif (is_array($expected)) {
            $start = hrtime(true);
            for ($i = 0; $i < $n; ++$i) {
                $j = $i & 3;
                if ($name($arg[$j]) !== $expected[$j]) throw new Exception('Wrong result for '.$name);
            }
        } else {
            $start = hrtime(true);
            for ($i = 0; $i < $n; ++$i) {
                if ($name($arg) !== $expected) throw new Exception('Wrong result for '.$name);
            }
        }
        $ns = hrtime(true) - $start;
        if ($round > 0) {
            printf("%s round=%d n=%d %.1f ns/op\n", $name, $round, $n, $ns / $n);
        }
    }
}
if ($rounds === 0) printf("%s: %d workloads PASS\n", $group, count($cases));

$status = function_exists('opcache_get_status') ? opcache_get_status(false) : false;
$jit = $status['jit'] ?? [];
printf("runtime opcache=%d cached_scripts=%d jit_enabled=%d jit_on=%d jit_kind=%d jit_buffer=%d\n",
    (int)($status['opcache_enabled'] ?? false),
    (int)($status['opcache_statistics']['num_cached_scripts'] ?? 0),
    (int)($jit['enabled'] ?? false),
    (int)($jit['on'] ?? false),
    (int)($jit['kind'] ?? -1),
    (int)($jit['buffer_size'] ?? 0));
