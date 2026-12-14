trigger SubscriptionTrigger on Subscription__c (before insert) {
    SubscriptionService.defaultStartDate(Trigger.new);
}