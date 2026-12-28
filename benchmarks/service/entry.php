<?php
declare(strict_types=1);

require_once __DIR__ . '/rules.php';
require_once 'rules.php';

return OrderList::firstFour($orders);
