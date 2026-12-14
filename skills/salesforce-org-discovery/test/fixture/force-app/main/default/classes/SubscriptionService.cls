public with sharing class SubscriptionService {
    // A subscription without a start date starts today.
    public static void defaultStartDate(List<Subscription__c> subscriptions) {
        for (Subscription__c s : subscriptions) {
            if (s.Start_Date__c == null) {
                s.Start_Date__c = Date.today();
            }
        }
    }

    @AuraEnabled(cacheable=true)
    public static Integer daysActive(Id subscriptionId) {
        Subscription__c s = [SELECT Start_Date__c FROM Subscription__c WHERE Id = :subscriptionId WITH USER_MODE];
        return s.Start_Date__c == null ? 0 : s.Start_Date__c.daysBetween(Date.today());
    }
}