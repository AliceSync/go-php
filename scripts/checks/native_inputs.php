<?php
declare(strict_types=1);
// Run only on reviewed files with testdata as the working directory.
require __DIR__ . '/variations.php';
for ($seed = 0; $seed < 64; ++$seed) {
    $output = variedData($seed);
    if (count($output) !== 37) throw new Exception('Unexpected result count');
    foreach ($output as $value) {
        if (!is_int($value)) throw new Exception('Unexpected result type');
    }
    echo $seed, ',', implode(',', $output), "\n";
}
