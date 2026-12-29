<?php
declare(strict_types=1);

spl_autoload_register(function (string $class): void {
    if ($class === 'ParcelRate') {
        require_once 'plugins/ParcelRate.php';
    }
});

$config = include 'config.php';
$rate = new ParcelRate($config['minimum']);
try {
    return $rate->quote($input);
} catch (HostError $e) {
    return $config['fallback'];
}
